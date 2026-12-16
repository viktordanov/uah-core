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
		if next.digest == nil || newer.digest != next.digest {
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
	if c := regular.continuation("id", []outputItem{}); c.digest != nil || len(c.input) != 1 {
		t.Fatal("ordinary input should stay on the direct path")
	}
	if c := regular.continuation("id", nil); c.digest != nil || c.input != nil {
		t.Fatal("unusable continuation retained the input")
	}
	a := wsRequest{input: [][]byte{[]byte("1"), []byte("23")}}
	b := wsRequest{input: [][]byte{[]byte("12"), []byte("3")}}
	if a.digestPrefix(2) == b.digestPrefix(2) {
		t.Fatal("different item boundaries must not match")
	}
}

func TestReleaseIdleInput(t *testing.T) {
	s := newWSServer(t)
	c := newWSClient(t, s)
	c.ws.ReleaseIdleInput() // no response yet
	history := c.turn(t, "m", nil, "one")
	c.ws.ReleaseIdleInput()
	c.ws.ReleaseIdleInput()
	c.ws.mu.Lock()
	last := c.ws.last
	c.ws.mu.Unlock()
	if last == nil || last.input != nil || last.digest == nil {
		t.Fatal("idle transport should only keep a digest of its input")
	}

	history = c.turn(t, "m", history, "two")
	c.ws.mu.Lock()
	last = c.ws.last
	c.ws.mu.Unlock()
	if last == nil || last.input == nil {
		t.Fatal("active turns should return to comparing ordinary inputs directly")
	}
	c.ws.ReleaseIdleInput()
	c.ws.mu.Lock()
	compact := c.ws.last
	c.ws.mu.Unlock()
	if last.digest == nil || compact == nil || compact.digest != last.digest || compact.input != nil {
		t.Fatal("going idle again should reuse the digest computed during resume")
	}
	history[0] = userItem("edited")
	c.turn(t, "m", history, "three")
	frames := s.creates()
	if len(frames) != 3 || frames[1].Conn != frames[0].Conn || frames[1].Previous != "resp_1" || len(frames[1].Input) != 1 {
		t.Fatalf("lost incremental send after idle: %+v", frames)
	}
	if frames[2].Previous != "" || len(frames[2].Input) != 5 {
		t.Fatalf("continued across an edit: %+v", frames[2])
	}
}

func TestReleaseIdleInputSkipsBusySocket(t *testing.T) {
	first := &continuation{input: [][]byte{[]byte("one")}, output: []outputItem{}}
	ws := &WebSocketTransport{last: first, inUse: true}
	ws.ReleaseIdleInput()
	if ws.last != first || len(first.input) == 0 {
		t.Fatal("changed the continuation of an active request")
	}
	ws.release()
	ws.ReleaseIdleInput()
	if ws.last == first || len(first.input) == 0 || ws.last.input != nil {
		t.Fatal("the old continuation must remain immutable for existing readers")
	}
}
