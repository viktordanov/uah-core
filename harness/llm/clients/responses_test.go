package clients_test

import (
	"testing"

	"github.com/viktordanov/uah-core/harness/llm/clients"
	"github.com/viktordanov/uah-core/harness/llm/provider"
)

func TestResponsesConfig(t *testing.T) {
	for _, p := range provider.All() {
		t.Run(p.Name, func(t *testing.T) {
			cfg, err := clients.ResponsesConfig(p.Name, "sample-key", p.BaseURL)
			if p.Name == provider.Codex {
				if err == nil {
					t.Fatal("subscription accepted generic client")
				}
				return
			}
			if err != nil || cfg.Endpoint != p.BaseURL+"/responses" {
				t.Fatalf("endpoint %q, err %v", cfg.Endpoint, err)
			}
			_, auth := cfg.Headers["Authorization"]
			if auth != (p.APIKeyEnvironment != "") {
				t.Fatal("wrong authorization mode")
			}
			cfg.Headers["X-Test"] = []string{"private"}
			next, err := clients.ResponsesConfig(p.Name, "another", p.BaseURL)
			if err != nil || next.Headers["X-Test"] != nil {
				t.Fatalf("headers leaked across clients: %v", err)
			}
			_, err = clients.ResponsesConfig(p.Name, "", p.BaseURL)
			if (err != nil) != (p.APIKeyEnvironment != "") {
				t.Fatal("wrong credential requirement")
			}
		})
	}
	if _, err := clients.ResponsesConfig("unknown", "sample", "http://127.0.0.1"); err == nil {
		t.Fatal("accepted unknown provider")
	}
}

func TestOpenResponsesRequiresTransport(t *testing.T) {
	cfg, err := clients.ResponsesConfig(provider.OpenAI, "key", "https://example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	if client, err := clients.OpenResponses(provider.OpenAI, nil, cfg); err == nil || client != nil {
		t.Fatalf("client %v, err %v", client, err)
	}
}
