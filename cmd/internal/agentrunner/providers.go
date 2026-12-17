package agentrunner

import (
	"github.com/viktordanov/uah-core/harness/llm/clients"
	"github.com/viktordanov/uah-core/harness/llm/clients/openaicodex"
	"github.com/viktordanov/uah-core/harness/llm/provider"
	"github.com/viktordanov/uah-core/harness/primitives"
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
	if name == provider.Codex {
		config, err := openaicodex.EnvironmentConfig(getenv)
		if err != nil {
			return nil, err
		}
		config.BaseURL, config.MaxAttempts = url, &attempts
		client, err := openaicodex.NewClient(config)
		if err != nil {
			return nil, err
		}
		return client, nil
	}
	config, err := clients.ResponsesConfig(name, key, url)
	if err != nil {
		return nil, err
	}
	config.MaxAttempts = &attempts
	client, err := clients.OpenResponses(name, primitives.NewRemoteClient(), config)
	if err != nil {
		return nil, err
	}
	return client, nil
}
