package responsesapi

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"testing/iotest"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/primitives"
)

func TestCanceledRequestDoesNotDisplaceWarmInput(t *testing.T) {
	var cache InputCache
	old, err := cache.encode([]llm.Item{userItem("warm")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a := &adapter{inputs: &cache}
	_, err = a.Respond(ctx, benchmarkRequest(5), llm.RequestOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	if len(cache.encoded) != len(old) || !bytes.Equal(cache.encoded[0], old[0]) {
		t.Fatal("canceled request changed the encoded history")
	}
}

func TestSharedInputCacheDoesNotCarryWebSocketContinuationAcrossChanges(t *testing.T) {
	first, second := newWSServer(t), newWSServer(t)
	ws := &WebSocketTransport{HTTP: http.DefaultTransport}
	defer ws.Close()
	remote := primitives.NewRemoteClientWithHTTPClient(&http.Client{Transport: ws})
	defer remote.Close()
	var cache InputCache
	var history []llm.Item
	for _, step := range []struct {
		server        *wsServer
		account, kind string
		continued     bool
	}{
		{first, "one", "string", false},
		{first, "one", "string", true},
		{first, "one", "number", false},  // tool schema changed
		{first, "two", "number", false},  // connection identity changed
		{second, "two", "number", false}, // endpoint changed
		{second, "two", "number", true},
	} {
		adapter, err := NewAdapter(remote, Config{Endpoint: step.server.URL, InputCache: &cache, Headers: http.Header{"X-Test-Account": {step.account}}})
		if err != nil {
			t.Fatal(err)
		}
		history = append(history, userItem("next"))
		req := llm.Request{
			Model: llm.Model{ID: "test"}, Input: history,
			Tools: []llm.Tool{{Type: llm.ToolFunction, Name: "test", Parameters: map[string]any{"type": step.kind}}},
		}
		received, err := adapter.Respond(t.Context(), req, llm.RequestOptions{})
		if err != nil {
			t.Fatal(err)
		}
		sends := step.server.creates()
		if len(sends) == 0 {
			t.Fatal("no WebSocket request")
		}
		got := sends[len(sends)-1]
		if (got.Previous != "") != step.continued || got.Full != len(history) {
			t.Fatalf("account=%s kind=%s: previous=%q, full=%d, wanted continuation=%t, full=%d", step.account, step.kind, got.Previous, got.Full, step.continued, len(history))
		}
		history = append(history, received.Output...)
	}
}

func TestRequestPayloadMatchesFullBody(t *testing.T) {
	history := benchmarkRequest(2)
	for _, tc := range []struct {
		name       string
		request    llm.Request
		extensions map[string]jsontext.Value
	}{
		{"empty", llm.Request{}, nil},
		{"one", llm.Request{Input: history.Input[:1]}, nil},
		{"normal", history, nil},
		{"extension input", llm.Request{}, map[string]jsontext.Value{"input": jsontext.Value(`[{"sample":"x"}]`)}},
		{"metadata", history, map[string]jsontext.Value{
			"client_metadata": jsontext.Value(`{"x":"metadata"}`),
			"custom":          jsontext.Value(`{"input":[0]}`),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, err := legacyRequestBody(tc.request, "session", tc.extensions)
			if err != nil {
				t.Fatal(err)
			}
			input, err := requestInput(tc.request.Input)
			if err != nil {
				t.Fatal(err)
			}
			body, err := prepareRequestBody(tc.request, input, "session", tc.extensions)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(body.bytes(), want) || body.size != int64(len(want)) {
				t.Fatalf("mismatched payload of size %d, want %d", body.size, len(want))
			}
			if err := iotest.TestReader(body.reader(), want); err != nil {
				t.Fatal(err)
			}
			parsed, err := body.webSocketRequest()
			if err != nil {
				t.Fatal(err)
			}
			legacy, err := parseWSRequest(want)
			if err != nil {
				t.Fatal(err)
			}
			oldFrame, _, _, err := legacy.frame(nil, "turn-state")
			if err != nil {
				t.Fatal(err)
			}
			frame, _, _, err := parsed.frame(nil, "turn-state")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(frame, oldFrame) {
				t.Fatal("websocket payload differs from the original message")
			}
			if len(input) > 0 && &parsed.input[0][0] != &input[0][0] {
				t.Fatal("websocket copied the input")
			}
			req := body.replay(&http.Request{})
			checkRequestReplay(t, req, want)
		})
	}
}

func checkRequestReplay(t *testing.T, req *http.Request, want []byte) {
	t.Helper()
	defer req.Body.Close()
	if req.ContentLength != int64(len(want)) {
		t.Fatalf("content length = %d, want %d", req.ContentLength, len(want))
	}
	// A second attempt can start before the first has finished reading.
	if _, err := io.ReadFull(req.Body, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	second, err := req.GetBody()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := iotest.TestReader(second, want); err != nil {
		t.Fatal(err)
	}
	if err := iotest.TestReader(req.Body, want[1:]); err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketPayloadRespectsConsumedOrWrappedReader(t *testing.T) {
	body, err := newRequestPayload([]byte(`{"input":[0]}`), 10, requestInputItems{[]byte(`"one"`), []byte(`"two"`)})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := webSocketPayload(body.reader()); err != nil || got != body {
		t.Fatalf("untouched reader rebuilt, err=%v", err)
	}
	want := body.bytes()
	for _, n := range []int{1, body.offset, body.offset + 1, len(want) - 1} {
		r := body.reader()
		if _, err := io.CopyN(io.Discard, r, int64(n)); err != nil {
			t.Fatal(err)
		}
		got, err := webSocketPayload(r)
		if err != nil || !bytes.Equal(got.bytes(), want[n:]) {
			t.Fatalf("consumed %d: unexpected payload, err=%v", n, err)
		}
	}
	short := io.NopCloser(io.LimitReader(body.reader(), 2))
	if got, err := webSocketPayload(short); err != nil || !bytes.Equal(got.bytes(), want[:2]) {
		t.Fatalf("wrapper ignored, err=%v", err)
	}
}

func TestRequestPayloadIndependentOfInputAndTrace(t *testing.T) {
	req := benchmarkRequest(2)
	var cache InputCache
	input, err := cache.encode(req.Input)
	if err != nil {
		t.Fatal(err)
	}
	body, err := prepareRequestBody(req, input, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(body.bytes())
	req.Input[2].Data.(llm.Reasoning).Raw[0] = 'x'
	req.Input[4].Data.(llm.ToolResult).Output[0].Value = "changed"
	clear(body.bytes())
	cache.Clear()
	if !bytes.Equal(want, body.bytes()) {
		t.Fatal("payload changed after source mutation, trace reuse or cache clearing")
	}
}
