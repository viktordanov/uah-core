package responsesapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/primitives"
)

// BenchmarkRespondHistory covers the real adapter and transport, including
// preparing the input. The local endpoint drains each request without parsing
// its history. Cold clears the input cache, leaving the connection warm.
// Idle releases the socket input before every follow-up. Burst releases it
// only once before the loop, then appends to the same active conversation.
// Compare equal iteration counts (-benchtime=40x) so the appended
// workloads grow by the same amount.
func BenchmarkRespondHistory(b *testing.B) {
	server := httptest.NewServer(http.HandlerFunc(acceptHistory))
	defer server.Close()
	for _, turns := range []int{100, 1000} {
		for _, mode := range []string{"http", "websocket", "http-cold", "websocket-idle", "websocket-burst", "http-append", "websocket-append"} {
			b.Run(fmt.Sprintf("turns=%d/%s", turns, mode), func(b *testing.B) {
				request := benchmarkRequest(turns)
				client := &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
				var incremental atomic.Int64
				socket := strings.HasPrefix(mode, "websocket")
				if socket {
					ws := &WebSocketTransport{HTTP: client.Transport, Sent: func(_ *http.Request, send WebSocketSend) {
						if send.Incremental {
							incremental.Add(1)
						}
					}}
					client.Transport = ws
					defer ws.Close()
				}
				remote := primitives.NewRemoteClientWithHTTPClient(client)
				defer remote.Close()
				var cache InputCache
				adapter, err := NewAdapter(remote, Config{Endpoint: server.URL, InputCache: &cache})
				if err != nil {
					b.Fatal(err)
				}
				if _, err := adapter.Respond(b.Context(), request, llm.RequestOptions{}); err != nil {
					b.Fatal(err)
				}
				if mode == "websocket-burst" {
					cache.Clear()
					client.Transport.(*WebSocketTransport).ReleaseIdleInput()
				}
				more := llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "Continue"}}
				b.ReportAllocs()
				for b.Loop() {
					switch mode {
					case "websocket-idle":
						cache.Clear()
						client.Transport.(*WebSocketTransport).ReleaseIdleInput()
						request.Input = append(request.Input, more)
					case "http-cold":
						cache.Clear()
					case "http-append", "websocket-append", "websocket-burst":
						request.Input = append(request.Input, more)
					}
					if _, err := adapter.Respond(b.Context(), request, llm.RequestOptions{}); err != nil {
						b.Fatal(err)
					}
				}
				if socket && incremental.Load() != int64(b.N) {
					b.Fatalf("incremental requests = %d, want %d", incremental.Load(), b.N)
				}
			})
		}
	}
}

// A 426 disables WebSocket upgrades for the rest of that transport's life.
// Each run uses a fresh transport and the same warm input cache, so it
// measures the upgrade attempt and replay of the full request over HTTP.
func BenchmarkRespondFallback(b *testing.B) {
	var upgrades atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			upgrades.Add(1)
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		acceptHistory(w, r)
	}))
	defer server.Close()
	request := benchmarkRequest(1000)
	var cache InputCache
	if _, err := cache.encode(request.Input); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		ws := &WebSocketTransport{HTTP: http.DefaultTransport.(*http.Transport).Clone()}
		remote := primitives.NewRemoteClientWithHTTPClient(&http.Client{Transport: ws})
		adapter, err := NewAdapter(remote, Config{Endpoint: server.URL, InputCache: &cache})
		if err != nil {
			b.Fatal(err)
		}
		_, err = adapter.Respond(b.Context(), request, llm.RequestOptions{})
		remote.Close()
		ws.Close()
		if err != nil {
			b.Fatal(err)
		}
	}
	if upgrades.Load() != int64(b.N) {
		b.Fatalf("upgrade attempts = %d, want %d", upgrades.Load(), b.N)
	}
}

func acceptHistory(w http.ResponseWriter, r *http.Request) {
	const done = `{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`
	if r.Header.Get("Upgrade") == "" {
		if n, err := io.Copy(io.Discard, r.Body); err != nil || n != r.ContentLength {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: "+done+"\n\n")
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(-1)
	for {
		if _, _, err := c.Read(r.Context()); err != nil {
			return
		}
		if err := c.Write(r.Context(), websocket.MessageText, []byte(done)); err != nil {
			return
		}
	}
}
