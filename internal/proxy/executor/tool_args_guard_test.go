package executor

import (
	"bytes"
	json "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"7router/proxy/internal/proxy"
)

// The qwen4-max failure this guard exists for, rebuilt on the wire: the
// arguments stream drafts of a `reason` key and never the field the schema
// requires. Captured from the router's requestDetails on 2026-12-05, where the
// inner object carried the same key three times.
func sseData(chunk any) string {
	raw, _ := json.Marshal(chunk)
	return "data: " + string(raw) + "\n\n"
}

func toolFragment(index int, args string) map[string]any {
	return map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{
				"tool_calls": []any{map[string]any{
					"type":  "function",
					"index": index,
					"function": map[string]any{
						"arguments": args,
					},
				}},
			},
		}},
	}
}

func buildQwenGarbageStream() []byte {
	var b strings.Builder
	b.WriteString(sseData(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"role": "assistant", "content": "", "reasoning_content": ""},
		}},
	}))
	b.WriteString(sseData(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"id": "call_d38f0a14e057449cbd505d24", "type": "function", "index": 0,
				"function": map[string]any{"name": "use_tool", "arguments": ""},
			}}},
		}},
	}))
	// The three drafts of the same key, exactly as the upstream streamed them.
	for _, frag := range []string{
		`{"arguments": {"reason": "`,
		`User requested to open https://example.com`,
		` ", "reason": "Opening the requested page", "reason": "Open https://example.com as requested"}, "name": "user_browser_open"}`,
	} {
		b.WriteString(sseData(toolFragment(0, frag)))
	}
	b.WriteString(sseData(map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
	}))
	b.WriteString("data: [DONE]\n\n")
	return []byte(b.String())
}

func buildValidToolStream() []byte {
	var b strings.Builder
	b.WriteString(sseData(map[string]any{
		"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"id": "call_1", "type": "function", "index": 0,
				"function": map[string]any{"name": "use_tool", "arguments": ""},
			}}},
		}},
	}))
	for _, frag := range []string{
		`{"name": "user_browser_open", `,
		`"arguments": {"url": "https://example.com"}`,
		`}`,
	} {
		b.WriteString(sseData(toolFragment(0, frag)))
	}
	b.WriteString(sseData(map[string]any{
		"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
	}))
	b.WriteString("data: [DONE]\n\n")
	return []byte(b.String())
}

// A refused stream must land in the fallback layer's lap as a retryable 502:
// nothing was written to the client, so the combo can move on.
func TestValidateStreamToolCallArgs_RefusesDuplicateKeyGarbage(t *testing.T) {
	err := validateStreamToolCallArgs(buildQwenGarbageStream())
	if err == nil {
		t.Fatal("expected the duplicate-key arguments to be refused, got nil")
	}
	var ue *proxy.UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected an *proxy.UpstreamError, got %T: %v", err, err)
	}
	if ue.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 so the fallback layer acts, got %d", ue.StatusCode)
	}
	if !strings.Contains(err.Error(), "use_tool") {
		t.Fatalf("expected the tool name in the failure, got: %v", err)
	}
}

func TestValidateStreamToolCallArgs_AcceptsWellFormedArguments(t *testing.T) {
	if err := validateStreamToolCallArgs(buildValidToolStream()); err != nil {
		t.Fatalf("expected a well-formed stream to pass, got: %v", err)
	}
}

func TestValidateStreamToolCallArgs_AcceptsStreamsWithoutToolCalls(t *testing.T) {
	stream := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"สวัสดี\"}}]}\n\ndata: [DONE]\n\n"
	if err := validateStreamToolCallArgs([]byte(stream)); err != nil {
		t.Fatalf("expected a content-only stream to pass, got: %v", err)
	}
}

func TestValidateStreamToolCallArgs_AcceptsEmptyArguments(t *testing.T) {
	stream := "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"c\",\"type\":\"function\",\"index\":0,\"function\":{\"name\":\"no_arg_tool\",\"arguments\":\"\"}}]}}]}\n\ndata: [DONE]\n\n"
	if err := validateStreamToolCallArgs([]byte(stream)); err != nil {
		t.Fatalf("expected empty arguments (a no-arg tool) to pass, got: %v", err)
	}
}

func TestValidateStreamToolCallArgs_RefusesTruncatedArguments(t *testing.T) {
	stream := "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"id\":\"c\",\"type\":\"function\",\"index\":0,\"function\":{\"name\":\"t\",\"arguments\":\"{\\\"url\\\": \"}}]}}]}\n\ndata: [DONE]\n\n"
	err := validateStreamToolCallArgs([]byte(stream))
	if err == nil {
		t.Fatal("expected truncated arguments to be refused, got nil")
	}
}

// A provider error frame inside a held tool-only turn is the peeker's finding
// too; the guard reports it the same way instead of serving a dead turn.
func TestValidateStreamToolCallArgs_RefusesInbandError(t *testing.T) {
	stream := "data: {\"error\":{\"message\":\"upstream exploded\",\"code\":503}}\n\ndata: [DONE]\n\n"
	err := validateStreamToolCallArgs([]byte(stream))
	if err == nil {
		t.Fatal("expected an in-band error frame to be refused, got nil")
	}
}

// The end-to-end property: garbage in, an error out, and the caller's closer
// still owns the upstream; valid in, the exact bytes back.
func TestGuardToolCallStream(t *testing.T) {
	upstream := bytes.NewReader(buildQwenGarbageStream())
	reader, err := guardToolCallStream(upstream)
	if err == nil {
		t.Fatal("expected the garbage stream to be refused")
	}
	if reader != nil {
		t.Fatalf("expected no reader on refusal, got %T", reader)
	}
	if upstream.Len() != 0 {
		t.Fatalf("expected the guard to have drained the stream, %d bytes left", upstream.Len())
	}

	validStream := buildValidToolStream()
	upstream = bytes.NewReader(validStream)
	reader, err = guardToolCallStream(upstream)
	if err != nil {
		t.Fatalf("expected the valid stream to pass, got: %v", err)
	}
	replayed, rerr := io.ReadAll(reader)
	if rerr != nil {
		t.Fatalf("replay read: %v", rerr)
	}
	if !bytes.Equal(replayed, validStream) {
		t.Fatalf("replayed stream differs from the original:\n got: %q\nwant: %q", replayed, validStream)
	}
	if upstream.Len() != 0 {
		t.Fatalf("expected the guard to have drained the stream, %d bytes left", upstream.Len())
	}
}

// A turn that writes prose before its tool calls stands the guard down —
// long answers must keep their time-to-first-token — and relays everything,
// arguments validated or not.
func TestGuardToolCallStream_StandsDownOnProse(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Let me open that.\"}}]}\n\n")
	b.Write(buildQwenGarbageStream())
	stream := b.Bytes()
	upstream := bytes.NewReader(stream)
	reader, err := guardToolCallStream(upstream)
	if err != nil {
		t.Fatalf("expected a prose-first stream to relay regardless of its arguments, got: %v", err)
	}
	replayed, rerr := io.ReadAll(reader)
	if rerr != nil {
		t.Fatalf("replay read: %v", rerr)
	}
	if !bytes.Equal(replayed, []byte(stream)) {
		t.Fatalf("stood-down stream must replay byte-for-byte, got %q", replayed)
	}
}

func TestGuardToolCallDocument(t *testing.T) {
	garbage := `{"choices":[{"message":{"tool_calls":[{"id":"c","type":"function","function":{"name":"use_tool","arguments":"{\"reason\": \"a\", \"reason\": \"b\"}"}}]}}]}`
	if err := guardToolCallDocument([]byte(garbage)); err == nil {
		t.Fatal("expected duplicate-key document arguments to be refused")
	}
	valid := `{"choices":[{"message":{"tool_calls":[{"id":"c","type":"function","function":{"name":"use_tool","arguments":"{\"name\":\"n\",\"arguments\":{\"url\":\"https://example.com\"}}"}}]}}]}`
	if err := guardToolCallDocument([]byte(valid)); err != nil {
		t.Fatalf("expected valid document arguments to pass, got: %v", err)
	}
	notACompletion := `{"error":{"message":"nope"}}`
	if err := guardToolCallDocument([]byte(notACompletion)); err != nil {
		t.Fatalf("expected a non-completion document to be ignored, got: %v", err)
	}
}

func TestRequestDeclaresTools(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"no tools key", `{"model":"m","messages":[{"role":"user","content":"hi"}]}`, false},
		{"tools array", `{"model":"m","tools":[{"type":"function","function":{"name":"t"}}]}`, true},
		{"empty tools", `{"model":"m","tools":[]}`, false},
		{"tools null", `{"model":"m","tools":null}`, false},
		{"the word inside a message", `{"model":"m","messages":[{"role":"user","content":"what tools do you have"}]}`, false},
		{"unparseable body", `{"model":`, false},
	}
	for _, tc := range cases {
		if got := requestDeclaresTools([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: requestDeclaresTools = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestVisibleTextDeltaAt(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"visible prose", `{"delta":{"content":"hello"}}`, 10},
		{"empty content placeholder", `{"delta":{"content":""}}`, -1},
		{"null content", `{"delta":{"content":null}}`, -1},
		{"reasoning_content is not prose", `{"delta":{"reasoning_content":"thinking…"}}`, -1},
		{"no content at all", `{"delta":{"role":"assistant"}}`, -1},
		{"empty before real", `{"delta":{"content":""}},{"delta":{"content":"real"}}`, 35},
	}
	for _, tc := range cases {
		if got := visibleTextDeltaAt([]byte(tc.body), 0); got != tc.want {
			t.Errorf("%s: visibleTextDeltaAt = %d, want %d", tc.name, got, tc.want)
		}
	}
}
