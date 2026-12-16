package primitives

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRemoteRequestBodyReplaysOnRetryAndRedirect(t *testing.T) {
	const payload = "0123456789"
	var seen atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || string(body) != payload || r.ContentLength != int64(len(payload)) {
			t.Errorf("unexpected %s, length=%d, body=%q, err=%v", r.Method, r.ContentLength, body, err)
		}
		switch seen.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
		case 3:
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	client := NewRemoteClient()
	defer client.Close()
	req := DefaultRemoteRequest("operation", "request", server.URL)
	req.Method = http.MethodPost
	req.RetryPolicy.InitialBackoff, req.RetryPolicy.MaxBackoff = 0, 0
	events := make(chan PrimitiveEvent)
	client.SendRequestWithBody(t.Context(), req, int64(len(payload)), func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(payload)), nil
	}, events)
	got := collectInternalEvents(events)
	if last := got[len(got)-1]; last.Type != PrimitiveEventRemoteCompleted || seen.Load() != 3 {
		t.Fatalf("got %d requests, last event %#v", seen.Load(), last)
	}
}

func TestRemoteRequestBodyFailure(t *testing.T) {
	client := NewRemoteClient()
	defer client.Close()
	req := DefaultRemoteRequest("operation", "request", "http://127.0.0.1")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fail := func() (io.ReadCloser, error) { return nil, errors.New("no payload") }
	for _, tc := range []struct {
		name string
		ctx  context.Context
		size int64
		open func() (io.ReadCloser, error)
		want PrimitiveEventType
	}{
		{"missing factory", t.Context(), 1, nil, PrimitiveEventFailed},
		{"invalid size", t.Context(), -1, fail, PrimitiveEventFailed},
		{"factory failed", t.Context(), 1, fail, PrimitiveEventFailed},
		{"nil body", t.Context(), 1, func() (io.ReadCloser, error) { return nil, nil }, PrimitiveEventFailed},
		{"canceled", ctx, 1, func() (io.ReadCloser, error) { t.Error("opened after cancellation"); return fail() }, PrimitiveEventCanceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan PrimitiveEvent)
			client.SendRequestWithBody(tc.ctx, req, tc.size, tc.open, events)
			got := collectInternalEvents(events)
			if len(got) != 1 || got[0].Type != tc.want {
				t.Fatalf("unexpected events: %+v", got)
			}
		})
	}
}
