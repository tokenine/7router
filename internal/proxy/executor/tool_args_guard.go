package executor

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"7router/proxy/internal/log"
	"7router/proxy/internal/proxy"
)

// A 200 with tool calls is not proof of a usable answer. Some models — qwen4-max
// through qwencloud observed on 2026-12-05 — answer a tool-calling turn with a
// 200 stream whose tool-call arguments are gibberish: `{"reason": "…", "reason":
// "…", "reason": "…"}`, the same key repeated with draft sentences and the
// argument the schema requires (a url, say) never emitted. The client parses
// that arguments string with duplicate keys collapsed to the last one, so the
// call arrives missing its required field and the turn fails downstream. HTTP
// said 200, so the combo never falls over: the broken model is sticky.
//
// The guard turns that failure into the 502 the fallback layer already knows
// how to act on (providers.RetryableStatusCodes): the tool-call fragments are
// held back from the client until the stream proves them parseable, and a
// stream that fails is refused before anything is written, so the combo moves
// on to the next model — or, on a single-model combo, the retry gets the model
// a second roll at the same dice that just came up garbage.
//
// Cost and bail-outs, in the order they are checked:
//
//   - Only requests that declare `tools` pay anything. Every other relay keeps
//     its zero-copy path.
//   - The moment the stream carries visible assistant prose, the guard stands
//     down and the stream relays live from its first byte. Prose answers are
//     the long ones; holding them for the tool-call check would cost every
//     long turn its time-to-first-token. The garbled turns observed carry only
//     reasoning and tool fragments, which is what the held window therefore
//     covers.
//   - A stream longer than toolCallGuardMaxBytes stands down the same way:
//     reasoning can run long, and past the cap the buffered replay stops being
//     cheaper than the risk.
//
// Claude-format upstreams are skipped at the call site: their wire shape is
// content blocks, not `choices[].delta.tool_calls`, and the translate paths
// own it.

// toolCallGuardMaxBytes bounds how much of a tool-calling stream is held while
// waiting for it to prove its arguments parseable. Tool-only turns land in the
// low tens of kilobytes; the cap exists so a pathological reasoning dump costs
// the stream its guard, not its liveness.
const toolCallGuardMaxBytes = 512 << 10

// contentKeySnippet matches a non-empty Chat-Completions visible-text delta.
// The leading quote anchors it away from "reasoning_content" (whose tail is
// `content":"` without the opening quote), and inside a JSON string every
// quote is escaped, so the snippet cannot occur inside an arguments fragment —
// only as a real key.
const contentKeySnippet = `"content":"`

// toolCallGuardOverlap is how far back behind the scanned frontier the next
// scan starts, so a snippet split across two reads is still seen once.
const toolCallGuardOverlap = len(contentKeySnippet)

// visibleTextDeltaAt reports the offset of the first snippet in b at or after
// `from` that opens a non-empty visible content value, or -1. Empty-content
// placeholders (`"content":""`, `"content":null`) are skipped: a role-first
// delta carries one and the real prose may follow.
func visibleTextDeltaAt(b []byte, from int) int {
	if from < 0 {
		from = 0
	}
	for i := from; i < len(b); {
		rel := bytes.Index(b[i:], []byte(contentKeySnippet))
		if rel < 0 {
			return -1
		}
		at := i + rel
		rest := b[at+len(contentKeySnippet):]
		if bytes.HasPrefix(rest, []byte(`"`)) || bytes.HasPrefix(rest, []byte("null")) {
			i = at + 1
			continue
		}
		return at
	}
	return -1
}

// requestDeclaresTools reports whether the request body offers tools. The
// cheap substring keeps bodies without the key on their zero-parse path; the
// targeted probe rejects the false positives (the word inside a message, an
// empty array) before the caller pays for buffering.
func requestDeclaresTools(body []byte) bool {
	if !bytes.Contains(body, []byte(`"tools"`)) {
		return false
	}
	var probe struct {
		Tools jsontext.Value `json:"tools"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return false
	}
	trimmed := bytes.TrimSpace(probe.Tools)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("[]"))
}

// guardToolCallStream holds a tool-calling stream until its arguments parse or
// a bail-out fires. It returns the reader to relay — the whole stream,
// buffered, when the guard stayed active; buffered head plus the live tail
// when it stood down — or an *proxy.UpstreamError whose 502 sends the combo to
// the next model. The caller's closer still owns r.
func guardToolCallStream(r io.Reader) (io.Reader, error) {
	var buf bytes.Buffer
	var rest io.Reader // set when the guard stood down with bytes still unread
	chunk := make([]byte, 32*1024)
	scanned := 0
	for {
		n, rerr := r.Read(chunk)
		if n > 0 {
			start := buf.Len()
			buf.Write(chunk[:n])
			if at := visibleTextDeltaAt(buf.Bytes(), max(start-toolCallGuardOverlap, scanned)); at >= 0 {
				log.Debug("executor", "tool-args guard stood down: visible prose arrived",
					"bytes", buf.Len())
				rest = r
				break
			}
			scanned = buf.Len()
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			// A mid-read network fault is the streaming path's verdict to make,
			// not ours: hand back what was read and let SSECopy classify the
			// abort exactly as it does unguarded.
			log.Debug("executor", "tool-args guard stood down: upstream read failed",
				"error", rerr.Error())
			rest = r
			break
		}
		if buf.Len() > toolCallGuardMaxBytes {
			log.Debug("executor", "tool-args guard stood down: stream exceeded cap",
				"bytes", buf.Len(), "cap", toolCallGuardMaxBytes)
			rest = r
			break
		}
	}
	if rest != nil {
		return io.MultiReader(bytes.NewReader(buf.Bytes()), rest), nil
	}
	if err := validateStreamToolCallArgs(buf.Bytes()); err != nil {
		return nil, err
	}
	return bytes.NewReader(buf.Bytes()), nil
}

// validateStreamToolCallArgs folds an SSE stream and refuses it when any tool
// call it carries has arguments that fail JSON parsing — the duplicate-key
// gibberish the guard exists for, and truncated fragments the client would
// choke on the same way. A stream without tool calls passes untouched.
func validateStreamToolCallArgs(stream []byte) error {
	fragments := map[int]*strings.Builder{}
	names := map[int]string{}
	var inband error
	scanErr := proxy.ScanStreamEvents(bytes.NewReader(stream), func(ev proxy.SSEEvent) bool {
		if code, msg, found := proxy.DetectInbandSSEError(append([]byte("data: "), ev.Data...)); found {
			inband = proxy.UpstreamFailure(code, msg)
			return false
		}
		if !bytes.Contains(ev.Data, []byte(`"tool_calls"`)) {
			return true
		}
		var chunk map[string]any
		if json.Unmarshal(ev.Data, &chunk) != nil {
			return true
		}
		choices, _ := chunk["choices"].([]any)
		for _, c := range choices {
			choice, ok := c.(map[string]any)
			if !ok {
				continue
			}
			delta, _ := choice["delta"].(map[string]any)
			if delta == nil {
				// Non-stream shape folded into an SSE relay (a relayed doc).
				delta, _ = choice["message"].(map[string]any)
			}
			calls, ok := delta["tool_calls"].([]any)
			if !ok {
				continue
			}
			for _, raw := range calls {
				tc, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				idx, hasIdx := streamToolCallIndex(tc)
				if !hasIdx {
					idx = len(fragments)
				}
				fb, known := fragments[idx]
				if !known {
					fb = &strings.Builder{}
					fragments[idx] = fb
				}
				fn, _ := tc["function"].(map[string]any)
				if name, ok := fn["name"].(string); ok && name != "" {
					names[idx] = name
				}
				if args, ok := fn["arguments"].(string); ok {
					fb.WriteString(args)
				}
			}
		}
		return true
	})
	if inband != nil {
		return inband
	}
	if scanErr != nil && len(fragments) == 0 {
		// Not an SSE stream at all (a single JSON document, say): the JSON
		// paths validate that shape; this guard has nothing to say.
		return nil
	}
	for _, idx := range sortedFragmentIndexes(fragments) {
		args := fragments[idx].String()
		if args == "" {
			continue
		}
		if err := refuseIfArgsUnparseable(names[idx], args); err != nil {
			return err
		}
	}
	return nil
}

// guardToolCallDocument validates the non-stream shape the same way: a 200
// document whose tool calls carry unparseable arguments becomes a 502 for the
// fallback layer instead of a turn the client cannot run.
func guardToolCallDocument(body []byte) error {
	var doc map[string]any
	if json.Unmarshal(body, &doc) != nil {
		return nil // a body that is not a completion document is not this guard's finding
	}
	choices, _ := doc["choices"].([]any)
	for _, c := range choices {
		choice, ok := c.(map[string]any)
		if !ok {
			continue
		}
		msg, ok := choice["message"].(map[string]any)
		if !ok {
			continue
		}
		calls, ok := msg["tool_calls"].([]any)
		if !ok {
			continue
		}
		for _, raw := range calls {
			tc, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := tc["function"].(map[string]any)
			name, _ := fn["name"].(string)
			args, _ := fn["arguments"].(string)
			if err := refuseIfArgsUnparseable(name, args); err != nil {
				return err
			}
		}
	}
	return nil
}

// refuseIfArgsUnparseable turns one tool call's arguments into a 502 when they
// do not parse. Empty arguments are a no-arg tool and pass; anything that
// parses — object, string, number — passes, because the failure this guard
// chases is malformed or duplicate-keyed fragments, not argument shapes the
// client may legitimately receive.
func refuseIfArgsUnparseable(name, args string) error {
	if args == "" {
		return nil
	}
	var parsed any
	// encoding/json/v2 rejects duplicate object members by default — the
	// exact pathology that hides a required argument behind repeated drafts
	// of the same key.
	if err := json.Unmarshal([]byte(args), &parsed); err != nil {
		if name == "" {
			name = "an unnamed tool"
		}
		log.Info("executor", "tool-args guard refused an upstream answer",
			"tool", name, "args_bytes", len(args), "reason", err.Error())
		return proxy.UpstreamFailure(http.StatusBadGateway,
			fmt.Sprintf("upstream returned unparseable tool-call arguments for %s with status 200", name))
	}
	return nil
}

// sortedFragmentIndexes orders the assembled fragments by tool-call index for
// deterministic validation (and stable log lines) regardless of map order.
func sortedFragmentIndexes(fragments map[int]*strings.Builder) []int {
	out := make([]int, 0, len(fragments))
	for idx := range fragments {
		out = append(out, idx)
	}
	sort.Ints(out)
	return out
}

// streamToolCallIndex reads a fragment's tool-call index the way the streaming
// contract writes it — a number, with some providers spelling a string — so a
// missing index falls back to emission order at the caller.
func streamToolCallIndex(tc map[string]any) (int, bool) {
	switch v := tc["index"].(type) {
	case float64:
		return int(v), true
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n, true
		}
	}
	return 0, false
}
