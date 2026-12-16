package responsesapi

import (
	"bytes"
	"slices"
	"testing"
)

func TestLargeSocketPrefix(t *testing.T) {
	one := []byte(`{"role":"user","content":"one"}`)
	two := []byte(`{"role":"user","content":"two"}`)
	for _, r := range []wsRequest{
		{input: [][]byte{one, two}, size: maxInputBytes + 1},
		{input: slices.Repeat([][]byte{one}, maxInputItems+1)},
	} {
		c := r.continuation("resp", []outputItem{})
		if c.input != nil {
			t.Fatal("idle socket retained an oversized input")
		}
		next := r
		next.input = append(slices.Clone(r.input), two)
		if got, reason := next.after(c); reason != "" || len(got) != 1 || !bytes.Equal(got[0], two) {
			t.Fatalf("append lost the continuation: reason %q, %d items", reason, len(got))
		}
		newer := next.continuation("resp2", []outputItem{})
		if next.large == nil || newer.large != next.large {
			t.Fatal("did not reuse the extended digest")
		}
		if suffix, reason := next.after(newer); reason != "" || len(suffix) != 0 {
			t.Fatal("the extended digest did not cover the whole input")
		}
		var rewind wsRequest
		if _, reason := rewind.after(c); reason != SendInputChanged {
			t.Fatal("continued after rewind")
		}
		next.input[0] = two
		if _, reason := next.after(c); reason != SendInputChanged {
			t.Fatal("continued across an edit at the start of the request")
		}
	}
	regular := wsRequest{input: [][]byte{one}, size: maxInputBytes}
	if c := regular.continuation("id", []outputItem{}); c.large != nil || len(c.input) != 1 {
		t.Fatal("ordinary input should stay on the direct path")
	}
	if c := regular.continuation("id", nil); c.large != nil || c.input != nil {
		t.Fatal("unusable continuation retained the input")
	}
	a := wsRequest{input: [][]byte{[]byte("1"), []byte("23")}}
	b := wsRequest{input: [][]byte{[]byte("12"), []byte("3")}}
	if a.digestPrefix(2) == b.digestPrefix(2) {
		t.Fatal("different item boundaries must not match")
	}
}
