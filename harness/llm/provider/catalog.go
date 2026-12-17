// Package provider holds the built-in provider catalog. It has no transport,
// credential or host dependencies, so validation never has to build a client.
package provider

import "slices"

const (
	OpenAI     = "openai"
	Codex      = "openai-codex"
	OpenRouter = "openrouter"
	Fireworks  = "fireworks"
	Ollama     = "ollama"

	CodexURL  = "https://chatgpt.com/backend-api/codex"
	OllamaURL = "http://localhost:11434/v1"
)

// Definition gives the endpoint and features a provider supports. A host
// may further restrict these by model, account and policy. An empty
// APIKeyEnvironment means the runner does not supply an API key.
type Definition struct {
	Name              string
	BaseURL           string
	DefaultModel      string
	APIKeyEnvironment string
	Priority          bool // service_tier priority
	WebSearch         bool // hosted web_search
	RemoteCompaction  bool // compact through the provider
}

// Keep the runner's display order. Callers only get copies.
var builtins = [...]Definition{
	{Name: Ollama, BaseURL: OllamaURL},
	{
		Name: OpenAI, BaseURL: "https://api.openai.com/v1", DefaultModel: "gpt-6-astra",
		APIKeyEnvironment: "OPENAI_API_KEY", Priority: true, WebSearch: true, RemoteCompaction: true,
	},
	{
		Name: Codex, BaseURL: CodexURL,
		Priority: true, WebSearch: true, RemoteCompaction: true,
	},
	{Name: OpenRouter, BaseURL: "https://openrouter.ai/api/v1", APIKeyEnvironment: "OPENROUTER_API_KEY"},
	{Name: Fireworks, BaseURL: "https://api.fireworks.ai/inference/v1", APIKeyEnvironment: "FIREWORKS_API_KEY"},
}

// All returns a fresh catalog in the standalone runner's order.
func All() []Definition { return slices.Clone(builtins[:]) }

// Names returns a fresh list in CLI and picker order, with Ollama last.
func Names() []string {
	names := make([]string, 0, len(builtins))
	for _, p := range builtins {
		if p.Name != Ollama {
			names = append(names, p.Name)
		}
	}
	return append(names, Ollama)
}

// Lookup returns a built-in definition without allocating a catalog.
func Lookup(name string) (Definition, bool) {
	for _, p := range builtins {
		if p.Name == name {
			return p, true
		}
	}
	return Definition{}, false
}
