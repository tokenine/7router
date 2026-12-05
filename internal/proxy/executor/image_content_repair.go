package executor

import (
	"bytes"
	json "encoding/json/v2"
	"net/http"
)

// Some chat-completions endpoints reject a turn that carries an image with
// "Unexpected item type in content" (invalid_parameter_error on 400) — a
// text-only model served behind an OpenAI-compatible facade the capability
// tables believe accepts vision. rakazo ↔ qwen4-max-preview / qwen3.7-max on
// the qwencloud token plan, observed 2026-12-05: the identical body streams
// fine once the one image_url item is removed, so the image is the whole
// finding, not an envelope quirk.
//
// imageContentRepair is an OnUpstreamError repair: on that exact 400 it drops
// every image_url item from the outgoing messages (replacing an emptied array
// with a text placeholder so the turn still says an attachment existed) and
// replays once. A second failure falls through to the original error like any
// unrepaired 400. It only rewrites when there is something to remove, so it
// can never loop.
func imageContentRepair(status int, detail []byte, body []byte) ([]byte, bool) {
	if status != http.StatusBadRequest {
		return nil, false
	}
	if !bytes.Contains(detail, []byte("Unexpected item type in content")) &&
		!bytes.Contains(detail, []byte("invalid_parameter_error")) {
		return nil, false
	}
	return stripImageContent(body)
}

// stripImageContent removes image_url items from every message content array.
// An array that held only images becomes a single text note, so an
// images-only user turn stays a valid multimodal-shaped turn that says an
// attachment was dropped rather than a suspicious empty array.
func stripImageContent(body []byte) ([]byte, bool) {
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return nil, false
	}
	msgs, _ := m["messages"].([]any)
	if len(msgs) == 0 {
		return nil, false
	}
	changed := false
	for _, raw := range msgs {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		items, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(items))
		hadImage := false
		for _, it := range items {
			block, ok := it.(map[string]any)
			if ok && block["type"] == "image_url" {
				hadImage = true
				continue
			}
			kept = append(kept, it)
		}
		if !hadImage {
			continue
		}
		changed = true
		if len(kept) == 0 {
			kept = []any{map[string]any{"type": "text", "text": "[an image was attached but this model cannot receive images]"}}
		}
		msg["content"] = kept
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, false
	}
	return out, true
}
