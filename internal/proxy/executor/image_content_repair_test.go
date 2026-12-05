package executor

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"net/http"
	"testing"
)

// The captured rakazo ↔ qwen3.7-max failure, reduced: a text-only endpoint 400s
// the whole turn over one image_url item.
const imageRejectDetail = `{"error":{"code":"invalid_parameter_error","param":null,"message":"The provided messages input is invalid. The error info is [Unexpected item type in content.]","type":"invalid_request_error"}}`

func TestImageContentRepair_StripsImagesOnTheContent400(t *testing.T) {
	body := []byte(`{"model":"m","messages":[
		{"role":"system","content":"sys"},
		{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c","type":"function","function":{"name":"t","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c","content":"ok"}]}`)
	repaired, ok := imageContentRepair(http.StatusBadRequest, []byte(imageRejectDetail), body)
	if !ok {
		t.Fatal("expected the image-bearing 400 to be repaired")
	}
	var out struct {
		Messages []struct {
			Role    string         `json:"role"`
			Content jsontext.Value `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(repaired, &out); err != nil {
		t.Fatalf("repaired body does not parse: %v", err)
	}
	if len(out.Messages) != 4 {
		t.Fatalf("message count changed: %d", len(out.Messages))
	}
	// The emptied multimodal turn becomes a text note instead of [] — an
	// images-only attachment must still say an attachment existed.
	var user struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(out.Messages[1].Content, &user.Content) != nil {
		t.Fatalf("user content is not a block array: %s", out.Messages[1].Content)
	}
	if len(user.Content) != 1 || user.Content[0].Type != "text" || user.Content[0].Text == "" {
		t.Fatalf("expected a single text placeholder for the dropped image, got %s", out.Messages[1].Content)
	}
	if bytes.Contains(repaired, []byte("image_url")) {
		t.Fatal("repaired body still carries image_url")
	}
	if !bytes.Contains(repaired, []byte(`"tool_calls"`)) {
		t.Fatal("repaired body lost the assistant tool_calls")
	}
}

func TestImageContentRepair_RefusesUnrelatedCases(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"plain"}]}]}`)
	for name, tc := range map[string]struct {
		status int
		detail string
		body   []byte
	}{
		"non-400 status":                        {http.StatusBadGateway, imageRejectDetail, body},
		"unrelated 400 message":                 {http.StatusBadRequest, `{"error":{"message":"model is overloaded"}}`, body},
		"400 without any images in the request": {http.StatusBadRequest, imageRejectDetail, []byte(`{"model":"m","messages":[{"role":"user","content":"text only"}]}`)},
	} {
		if _, ok := imageContentRepair(tc.status, []byte(tc.detail), tc.body); ok {
			t.Errorf("%s: expected no repair, got one", name)
		}
	}
}

func TestStripImageContent_PreservesEverythingElse(t *testing.T) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url","image_url":{"url":"data:x"}},{"type":"text","text":"b"}]}],"tools":[{"type":"function","function":{"name":"n"}}],"reasoning_effort":"medium"}`)
	repaired, ok := stripImageContent(body)
	if !ok {
		t.Fatal("expected a change")
	}
	var out map[string]any
	if json.Unmarshal(repaired, &out) != nil {
		t.Fatalf("repaired body does not parse")
	}
	if _, hasTools := out["tools"]; !hasTools {
		t.Fatal("tools lost")
	}
	if _, hasEffort := out["reasoning_effort"]; !hasEffort {
		t.Fatal("reasoning_effort lost")
	}
}
