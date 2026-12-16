// Package clients describes the built-in providers shared by the standalone
// runner and embedded hosts. Each host supplies its own client constructors.
package clients

import (
	"github.com/viktordanov/uah-core/harness/llm/clients/ollama"
	"github.com/viktordanov/uah-core/harness/llm/clients/openaicodex"
)

// Provider gives endpoint defaults and supported provider features. A host
// may further restrict these by model, account and policy. Empty APIKeyEnvironment
// means that the client does not take a key from the runner.
type Provider struct {
	Name              string
	BaseURL           string
	DefaultModel      string
	APIKeyEnvironment string
	Priority          bool // service_tier priority
	WebSearch         bool // hosted web_search
	RemoteCompaction  bool // compact through the provider
}

// DefaultProviders returns a fresh catalog in the runner's display order.
func DefaultProviders() []Provider {
	return []Provider{
		{Name: "ollama", BaseURL: ollama.BaseURL},
		{
			Name: "openai", BaseURL: "https://api.openai.com/v1", DefaultModel: "gpt-6-astra",
			APIKeyEnvironment: "OPENAI_API_KEY", Priority: true, WebSearch: true, RemoteCompaction: true,
		},
		{
			Name: "openai-codex", BaseURL: openaicodex.BaseURL,
			Priority: true, WebSearch: true, RemoteCompaction: true,
		},
		{Name: "openrouter", BaseURL: "https://openrouter.ai/api/v1", APIKeyEnvironment: "OPENROUTER_API_KEY"},
		{Name: "fireworks", BaseURL: "https://api.fireworks.ai/inference/v1", APIKeyEnvironment: "FIREWORKS_API_KEY"},
	}
}
