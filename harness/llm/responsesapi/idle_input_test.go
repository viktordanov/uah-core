package responsesapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
)

func idleRequest() llm.Request {
	r := benchmarkRequest(1)
	r.Input[4].Data.(llm.ToolResult).Output[0].Value = strings.Repeat("x", 1<<20)
	return r
}

func idleCall(t *testing.T, c *wsClient, r llm.Request) llm.Request {
	t.Helper()
	res, err := c.Respond(t.Context(), r, llm.RequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c.Adapter.(*adapter).inputs.Clear()
	c.ws.ReleaseIdleInput()
	c.ws.mu.Lock()
	last := c.ws.last
	c.ws.mu.Unlock()
	if last == nil || last.input != nil || last.digest == nil || last.keys.keys != nil || last.keys.slot != nil {
		t.Fatal("idle socket did not release its input and keys")
	}
	canonical, err := requestInput(llm.InputForTools(r.Input, r.Tools))
	check := wsRequest{input: canonical}
	if err != nil || last.digest.count != len(canonical) || last.digest.sum != check.digestPrefix(len(canonical)) {
		t.Fatalf("socket digest differs from the complete input, err=%v", err)
	}
	r.Input = append(slices.Clone(r.Input), res.Output...)
	r.Input = append(r.Input, userItem("next"))
	return r
}

// All fallbacks must send exactly the canonical bytes even if an earlier
// attempt already wrote a suffix on a connection the server has forgotten.
func TestIdleContinuation(t *testing.T) {
	for _, name := range []string{"lost", "reset", "replacement", "tool", "reasoning", "schema", "output"} {
		t.Run(name, func(t *testing.T) {
			s := newWSServer(t)
			c := newWSClient(t, s)
			req := idleCall(t, c, idleRequest())
			cache := c.Adapter.(*adapter).inputs
			if cache.hints == nil || cache.hints.Load() == nil || cache.encoded != nil || cache.items != nil {
				t.Fatal("expected only a compact continuation hint")
			}
			switch name {
			case "lost":
				// Extend the verified digest twice before the server loses the ID.
				for range 2 {
					req = idleCall(t, c, req)
				}
				for _, frame := range s.creates()[1:] {
					if len(frame.Input) != 1 || frame.Previous == "" {
						t.Fatal("append lost its continuation")
					}
				}
				c.ws.mu.Lock()
				c.ws.last.id = "expired"
				c.ws.mu.Unlock()
			case "reset":
				c.ws.CloseIdleConnections()
			case "replacement":
				req.Input[0] = userItem("correction")
			case "tool":
				req.Input[4].Data.(llm.ToolResult).Output[0].Value = "changed"
			case "reasoning":
				raw := req.Input[2].Data.(llm.Reasoning).Raw
				raw[bytes.Index(raw, []byte("gAAAA"))] = 'y'
			case "schema":
				req.Tools[0].Parameters["type"] = "number"
			case "output":
				i := len(req.Input) - 2
				data := req.Input[i].Data.(llm.Message)
				data.Text = "corrected"
				req.Input[i].Data = data
			}
			idleCall(t, c, req)
			if name == "lost" {
				sends := c.reported()
				if len(sends) != 5 || !sends[3].Incremental || sends[4].Incremental || sends[4].Reason != SendNotFound {
					t.Fatalf("sends=%+v", sends)
				}
			}
			frames := s.creates()
			got := frames[len(frames)-1]
			want, err := requestInput(req.Input)
			if err != nil || got.Previous != "" || len(got.Input) != len(want) {
				t.Fatalf("incomplete replay, err=%v", err)
			}
			for i := range want {
				if !bytes.Equal(got.Input[i], want[i]) {
					t.Fatalf("item %d differs", i)
				}
			}
		})
	}
}

// A wrapper, HTTP retry or trace can read the original request long after
// the application has changed its own copy. Readers have separate cursors.
func TestIdleRequestBodies(t *testing.T) {
	c := newWSClient(t, newWSServer(t))
	r := idleRequest()
	r.Input[2].Data = llm.Reasoning{Raw: []byte(` { "type" : "reasoning", "summary":[ "a\u0020b\n\"c" ], "extra":[1.25e+02, -0.0, 0.0000001234] } `)}
	req := idleCall(t, c, r)
	req.Input = append(req.Input, benchmarkRequest(1).Input[2])
	body, err := c.Adapter.(*adapter).preparePayload(req, "")
	if err != nil || body.pending == nil || body.input[0] != nil {
		t.Fatalf("did not defer the prefix, err=%v", err)
	}
	want, err := requestBody(req, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	cache := c.Adapter.(*adapter).inputs
	canonical, err := requestInputItem(req.Input[2], "")
	if err != nil || len(cache.items) != len(req.Input) || len(cache.encoded) != len(req.Input) || !bytes.Equal(cache.encoded[2], canonical) {
		t.Fatal("expected sparse cache to hold canonical reasoning bytes")
	}
	ws, err := body.webSocketRequest()
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.materialize(); err != nil {
		t.Fatal(err)
	}
	if len(ws.input[2]) == 0 || &ws.input[2][0] != &cache.encoded[2][0] {
		t.Fatal("full replay copied frozen reasoning")
	}
	for i := body.pending.hint.wire.count; i < len(ws.input); i++ {
		if len(ws.input[i]) == 0 || &ws.input[i][0] != &body.input[i][0] {
			t.Fatalf("full replay repeated suffix encoding at %d", i)
		}
	}
	cache.Clear()
	if cache.items != nil || cache.encoded != nil {
		t.Fatal("idle cache still owns sparse reasoning")
	}
	req.Input[2].Data.(llm.Reasoning).Raw[0] = '?'
	req.Input[len(req.Input)-1].Data.(llm.Reasoning).Raw[0] = '?'
	req.Input[4].Data.(llm.ToolResult).Output[0].Value = "overwritten"
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			replay := body.replay(&http.Request{})
			defer replay.Body.Close()
			got, err := io.ReadAll(replay.Body)
			if err != nil || int64(len(want)) != replay.ContentLength || !bytes.Equal(got, want) {
				t.Errorf("different replay, err=%v", err)
			}
		})
	}
	wg.Wait()
	if !bytes.Equal(body.bytes(), want) {
		t.Fatal("different trace")
	}
}

func TestIdlePrefixObservesLegacySearchReply(t *testing.T) {
	c := newWSClient(t, newWSServer(t))
	req := idleRequest()
	req.Tools = append(req.Tools, llm.Tool{Type: llm.ToolSearch, Name: "tool_search"})
	req.Input = append(req.Input,
		llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "c", Name: "tool_search", Arguments: "{}", Search: true}},
		llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "c"}},
	)
	req = idleCall(t, c, req)
	req.Input = append(req.Input, llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "c", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultTool, Value: `{"Type":"function","Name":"x"}`}}}})
	cache := c.Adapter.(*adapter).inputs
	got, _, pending, err := cache.prepare(req.Input)
	if err != nil || pending != nil {
		t.Fatalf("reused a reclassified result, err=%v", err)
	}
	want, err := requestInput(req.Input)
	if err != nil || !slices.EqualFunc(got, want, bytes.Equal) {
		t.Fatalf("changed search result, err=%v", err)
	}
}

// Releasing a busy socket must not displace its in-flight continuation.
// A second caller using this cache can safely fall back to HTTP.
func TestBusyIdleContinuation(t *testing.T) {
	s := newWSServer(t)
	c := newWSClient(t, s)
	req := idleCall(t, c, idleRequest())
	hold := make(chan struct{})
	arrived := make(chan struct{})
	s.mu.Lock()
	s.answer = func(n int) wsAnswer {
		if n == 2 {
			close(arrived)
			return wsAnswer{Hold: hold}
		}
		return wsAnswer{}
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Respond(ctx, req, llm.RequestOptions{}); done <- err }()
	select {
	case <-arrived:
	case <-ctx.Done():
		close(hold)
		t.Fatal(ctx.Err())
	}
	c.ws.ReleaseIdleInput()
	c.Adapter.(*adapter).inputs.Clear()
	_, err := c.Respond(ctx, req, llm.RequestOptions{})
	close(hold)
	first := <-done
	sends := c.reported()
	if first != nil || err != nil || len(sends) != 3 || !sends[1].Incremental || sends[2].Reason != SendBusy {
		t.Fatalf("first %v concurrent %v sends %+v", first, err, sends)
	}
}

func TestIdleContinuationRewarmsCache(t *testing.T) {
	s := newWSServer(t)
	c := newWSClient(t, s)
	req := idleCall(t, c, idleRequest())
	cache := c.Adapter.(*adapter).inputs
	var first, reasoning []byte
	for i := range 3 {
		res, err := c.Respond(t.Context(), req, llm.RequestOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if cache.hints.Load() != nil {
			t.Fatal("active socket published another idle hint")
		}
		if i == 0 {
			if len(cache.encoded) != len(req.Input) || len(cache.encoded[2]) == 0 || cache.encoded[0] != nil {
				t.Fatal("first request after idle should only cache immutable reasoning")
			}
			reasoning = cache.encoded[2]
		} else {
			if len(cache.encoded) != len(req.Input) {
				t.Fatal("active cache did not refill")
			}
			if len(cache.encoded[2]) == 0 || &reasoning[0] != &cache.encoded[2][0] {
				t.Fatal("active request repeated the reasoning encoding")
			}
			if len(cache.encoded[0]) == 0 || (first != nil && &first[0] != &cache.encoded[0][0]) {
				t.Fatal("active cache did not reuse the encoded prefix")
			}
			first = cache.encoded[0]
		}
		req.Input = append(req.Input, res.Output...)
		req.Input = append(req.Input, userItem("next"))
	}
	for _, frame := range s.creates()[1:] {
		if len(frame.Input) != 1 || frame.Previous == "" {
			t.Fatal("active append lost its continuation")
		}
	}
}

func TestClearDuringIdleMismatch(t *testing.T) {
	c := newWSClient(t, newWSServer(t))
	req := idleCall(t, c, idleRequest())
	cache := c.Adapter.(*adapter).inputs
	start := cache.snapshot()
	hint := start.hints.Swap(nil)
	if hint == nil {
		t.Fatal("expected an idle hint")
	}
	req.Input[0] = userItem("correction")
	// Interleave a clear between the start of preparation and the fallback.
	cache.Clear()
	var keys requestKeys
	if in, err := resumeInput(req.Input, hint, &keys); err != nil || in != nil {
		t.Fatalf("expected a changed prefix, err=%v", err)
	}
	if _, err := cache.encodeKeys(req.Input, &keys, start); err != nil {
		t.Fatal(err)
	}
	if cache.encoded != nil || cache.items != nil {
		t.Fatal("fallback restored a request cleared during preparation")
	}
}
