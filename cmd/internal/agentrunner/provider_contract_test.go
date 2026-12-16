package agentrunner

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm"
)

// Hold the runner's wire behavior fixed while both hosts start reading
// the same catalog. Each client uses an explicit endpoint and unknown model.
func TestBuiltInProviderRequests(t *testing.T) {
	providers := DefaultProviders()
	want := []struct{ name, url, model, key, affinity string }{
		{"ollama", "http://localhost:11434/v1", "", "", ""},
		{"openai", "https://api.openai.com/v1", "gpt-6-astra", "OPENAI_API_KEY", ""},
		{"openai-codex", "https://chatgpt.com/backend-api/codex", "", "", "session-id"},
		{"openrouter", "https://openrouter.ai/api/v1", "", "OPENROUTER_API_KEY", "x-session-id"},
		{"fireworks", "https://api.fireworks.ai/inference/v1", "", "FIREWORKS_API_KEY", "x-session-affinity"},
	}
	if len(providers) != len(want) {
		t.Fatalf("got %d providers, want %d", len(providers), len(want))
	}
	for i, p := range providers {
		w := want[i]
		t.Run(w.name, func(t *testing.T) {
			if p.Name != w.name || p.BaseURL != w.url || p.DefaultModel != w.model ||
				p.APIKeyEnvironment != w.key || p.NewClient == nil {
				t.Fatalf("unexpected defaults for %s", w.name)
			}
			isCodex := p.Name == "openai-codex"
			server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/responses" || r.Method != http.MethodPost || r.Header.Get("Accept") != "text/event-stream" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var body struct {
					Model  string `json:"model"`
					Stream bool   `json:"stream"`
					Cache  string `json:"prompt_cache_key"`
					Output int    `json:"max_output_tokens"`
					Tools  []struct {
						Name string `json:"name"`
					} `json:"tools"`
					Reasoning struct {
						Effort string `json:"effort"`
					} `json:"reasoning"`
				}
				if err := json.UnmarshalRead(r.Body, &body); err != nil {
					t.Error(err)
				}
				if !body.Stream || body.Model != "unknown" || body.Reasoning.Effort != "high" ||
					len(body.Tools) != 1 || body.Tools[0].Name != "weather" {
					t.Errorf("unexpected request %+v", body)
				}
				if (body.Cache != "") != (isCodex || w.name == "openai") ||
					(w.affinity != "" && r.Header.Get(w.affinity) == "") {
					t.Error("wrong cache-key placement")
				}
				if (!isCodex && body.Output != 4096) || (isCodex && body.Output != 0) {
					t.Errorf("max_output_tokens = %d", body.Output)
				}
				rw.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(rw, "data: "+`{"type":"response.completed","response":{"id":"r","status":"completed","output":[]}}`+"\n\n")
			}))
			defer server.Close()
			client, err := p.NewClient("test", server.URL, 1, func(k string) string {
				return map[string]string{"OPENAI_CODEX_ACCESS_TOKEN": "test", "OPENAI_CODEX_ACCOUNT_ID": "acct"}[k]
			})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			req := llm.Request{
				Model: llm.Model{ID: "unknown", ReasoningEffort: llm.ReasoningEffortHigh, MaxOutputTokens: new(int64(4096))},
				Input: []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "weather?"}}},
				Tools: []llm.Tool{{Type: llm.ToolFunction, Name: "weather", Parameters: map[string]any{"type": "object"}}},
			}
			opt := llm.RequestOptions{CacheKey: "one-session"}
			if isCodex {
				if _, err := client.Respond(t.Context(), req, opt); err == nil || err.Error() != "codex does not support max_output_tokens" {
					t.Fatalf("max_output_tokens accepted or wrong error: %v", err)
				}
				req.Model.MaxOutputTokens = nil
			}
			if got, err := client.Respond(t.Context(), req, opt); err != nil || got.Stop != llm.StopComplete {
				t.Fatalf("got %+v, error %v", got, err)
			}
		})
	}
}
