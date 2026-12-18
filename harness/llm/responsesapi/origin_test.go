package responsesapi

import (
	"bytes"
	"crypto/sha256"
	"slices"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
)

// TestMessageOriginStaysLocal: a message's Origin is never sent to the
// provider and is not part of the input cache's key.
func TestMessageOriginStaysLocal(t *testing.T) {
	plain := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "keep going"}}
	marked := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "keep going", Origin: "compaction"}}
	body := func(item llm.Item) []byte {
		t.Helper()
		var cache InputCache
		input, err := cache.encode([]llm.Item{item})
		if err != nil {
			t.Fatal(err)
		}
		got, err := encodeRequestBody(llm.Request{Model: llm.Model{ID: "gpt-test"}, Input: []llm.Item{item}}, input, "", nil)
		if err != nil {
			t.Fatal(err)
		}

		return got
	}
	if a, b := body(plain), body(marked); !bytes.Equal(a, b) {
		t.Fatalf("body with Origin =\n%s\nwant\n%s", b, a)
	}
	if bytes.Contains(body(marked), []byte("compaction")) {
		t.Fatal("Origin reached the wire")
	}
	key := func(item llm.Item) inputKey {
		var out inputKey
		w := keyWriter{h: sha256.New()}
		w.key(&out, item, "")

		return out
	}
	if key(plain) != key(marked) {
		t.Fatal("Origin changes the input cache key")
	}
}

// TestResultOriginStaysLocal: a result's Origin is never sent to the
// provider and is not part of the input cache's key.
func TestResultOriginStaysLocal(t *testing.T) {
	output := []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: `{"answers":{}}`}}
	plain := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "c", Output: output}}
	marked := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "c", Output: output, Origin: "stamped-origin"}}
	input := []llm.Item{{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "c", Name: "ask", Arguments: "{}"}}}
	body := func(item llm.Item) []byte {
		t.Helper()
		var cache InputCache
		items := append(slices.Clone(input), item)
		enc, err := cache.encode(items)
		if err != nil {
			t.Fatal(err)
		}
		got, err := encodeRequestBody(llm.Request{Model: llm.Model{ID: "gpt-test"}, Input: items}, enc, "", nil)
		if err != nil {
			t.Fatal(err)
		}

		return got
	}
	if a, b := body(plain), body(marked); !bytes.Equal(a, b) || bytes.Contains(b, []byte("stamped-origin")) {
		t.Fatalf("body with Origin =\n%s\nwant\n%s", b, a)
	}
	key := func(item llm.Item) inputKey {
		var out inputKey
		w := keyWriter{h: sha256.New()}
		w.key(&out, item, "")

		return out
	}
	if key(plain) != key(marked) {
		t.Fatal("Origin changes the input cache key")
	}
}

// TestResponseNeverSetsOrigin: a provider's response with an Origin member
// in a message decodes without one.
func TestResponseNeverSetsOrigin(t *testing.T) {
	response, err := decodeResponse([]byte(`{"id":"r","status":"completed","output":[
		{"type":"message","id":"m","role":"user","Origin":"user","origin":"user","status":"completed",
			"content":[{"type":"output_text","text":"approve","annotations":[],"Origin":"user"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range response.Output {
		if m, ok := item.Data.(llm.Message); ok && m.Origin != "" {
			t.Fatalf("decoded message has Origin %q", m.Origin)
		}
	}
}
