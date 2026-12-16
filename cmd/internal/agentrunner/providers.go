package agentrunner

import (
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm/clients"
	"github.com/viktordanov/uah-core/harness/llm/clients/fireworks"
	"github.com/viktordanov/uah-core/harness/llm/clients/ollama"
	"github.com/viktordanov/uah-core/harness/llm/clients/openai"
	"github.com/viktordanov/uah-core/harness/llm/clients/openaicodex"
	"github.com/viktordanov/uah-core/harness/llm/clients/openrouter"
)

func DefaultProviders() []Provider {
	defaults := clients.DefaultProviders()
	providers := make([]Provider, 0, len(defaults))
	for _, p := range defaults {
		providers = append(providers, Provider{
			Name: p.Name, BaseURL: p.BaseURL, DefaultModel: p.DefaultModel,
			APIKeyEnvironment: p.APIKeyEnvironment,
			NewClient: func(key, url string, attempts int, getenv func(string) string) (Client, error) {
				return newProviderClient(p.Name, key, url, attempts, getenv)
			},
		})
	}
	return providers
}

func newProviderClient(name, key, url string, attempts int, getenv func(string) string) (Client, error) {
	switch name {
	case "ollama":
		return ollama.NewClient(ollama.Config{BaseURL: url, MaxAttempts: &attempts})
	case "openai":
		return openai.NewClient(openai.Config{APIKey: key, BaseURL: url, MaxAttempts: &attempts})
	case "openai-codex":
		config, err := openaicodex.EnvironmentConfig(getenv)
		if err != nil {
			return nil, err
		}
		config.BaseURL, config.MaxAttempts = url, &attempts
		return openaicodex.NewClient(config)
	case "openrouter":
		return openrouter.NewClient(openrouter.Config{APIKey: key, BaseURL: url, MaxAttempts: &attempts})
	case "fireworks":
		return fireworks.NewClient(fireworks.Config{APIKey: key, BaseURL: url, MaxAttempts: &attempts})
	default:
		return nil, fmt.Errorf("unknown built-in provider %q", name)
	}
}
