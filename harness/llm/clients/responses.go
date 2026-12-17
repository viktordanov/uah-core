package clients

import (
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/clients/fireworks"
	"github.com/viktordanov/uah-core/harness/llm/clients/ollama"
	"github.com/viktordanov/uah-core/harness/llm/clients/openai"
	"github.com/viktordanov/uah-core/harness/llm/clients/openrouter"
	"github.com/viktordanov/uah-core/harness/llm/provider"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/primitives"
)

// ResponsesConfig builds a provider's request settings without owning the
// transport. Codex requires a separate login and a restricted endpoint.
func ResponsesConfig(name, key, baseURL string) (responsesapi.Config, error) {
	switch name {
	case provider.Ollama:
		return ollama.Config{BaseURL: baseURL}.ResponsesConfig()
	case provider.OpenRouter:
		return openrouter.Config{APIKey: key, BaseURL: baseURL}.ResponsesConfig()
	case provider.Fireworks:
		return fireworks.Config{APIKey: key, BaseURL: baseURL}.ResponsesConfig()
	}
	// A compatible keyed endpoint needs only a catalog entry.
	if p, ok := provider.Lookup(name); ok && p.APIKeyEnvironment != "" {
		return openai.Config{APIKey: key, BaseURL: baseURL}.ResponsesConfig()
	}
	return responsesapi.Config{}, fmt.Errorf("provider %q requires a dedicated client", name)
}

// ResponsesClient owns its transport for the lifetime of the adapter.
type ResponsesClient struct {
	llm.Adapter
	remote *primitives.RemoteClient
}

func (c *ResponsesClient) Close() error { return c.remote.Close() }

// OpenResponses takes ownership of remote, including on failure. Hosts can
// change transport, cache and retry policy without duplicating usage decoding.
func OpenResponses(name string, remote *primitives.RemoteClient, cfg responsesapi.Config) (*ResponsesClient, error) {
	adapter, err := responsesapi.NewAdapter(remote, cfg)
	if err != nil {
		if remote != nil {
			_ = remote.Close()
		}
		return nil, err
	}
	if name == provider.Fireworks {
		adapter = &fireworks.Client{Adapter: adapter}
	}
	return &ResponsesClient{Adapter: adapter, remote: remote}, nil
}
