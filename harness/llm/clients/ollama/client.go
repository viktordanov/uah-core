package ollama

import (
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/provider"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/primitives"
)

const BaseURL = provider.OllamaURL

type Config struct {
	BaseURL     string
	MaxAttempts *int
}

type Client struct {
	llm.Adapter
	remote *primitives.RemoteClient
}

// ResponsesConfig returns a fresh configuration for hosts with their own transport.
func (config Config) ResponsesConfig() (responsesapi.Config, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		baseURL = BaseURL
	}
	return responsesapi.Config{
		Endpoint:    baseURL + "/responses",
		Headers:     map[string][]string{"Content-Type": {"application/json"}},
		MaxAttempts: config.MaxAttempts,
	}, nil
}

func NewClient(config Config) (*Client, error) {
	cfg, err := config.ResponsesConfig()
	if err != nil {
		return nil, err
	}
	remote := primitives.NewRemoteClient()
	adapter, err := responsesapi.NewAdapter(remote, cfg)
	if err != nil {
		_ = remote.Close()
		return nil, err
	}
	return &Client{Adapter: adapter, remote: remote}, nil
}

func (client *Client) Close() error {
	return client.remote.Close()
}
