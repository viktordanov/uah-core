package inbox

import (
	"encoding/json/v2"
	"testing"
)

// TestInputOriginPersists: the store keeps an input's Origin, leaves it
// out when empty, and an input stored before it existed decodes without.
func TestInputOriginPersists(t *testing.T) {
	data, err := json.Marshal(Input{ID: "a", Kind: InputExternal, Payload: []byte(`"hi"`), Origin: "user"})
	if err != nil {
		t.Fatal(err)
	}
	var got Input
	if err := json.Unmarshal(data, &got); err != nil || got.Origin != "user" {
		t.Fatalf("round trip = %#v, %v", got, err)
	}
	var old Input
	if err := json.Unmarshal([]byte(`{"ID":"a","Kind":"external","Payload":"hi"}`), &old); err != nil || old.Origin != "" {
		t.Fatalf("old input = %#v, %v", old, err)
	}
	plain, _ := json.Marshal(Input{ID: "a", Kind: InputExternal})
	if string(plain) != `{"ID":"a","Kind":"external"}` {
		t.Fatalf("empty Origin encoded: %s", plain)
	}
}
