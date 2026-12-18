package responsesapi

import (
	"bytes"
	"crypto/sha256"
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
