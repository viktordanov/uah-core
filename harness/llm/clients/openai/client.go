package openai

import (
	"errors"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/primitives"
)

type Config struct {
	APIKey      string
	BaseURL     string
	MaxAttempts *int
	Trace       func(Exchange)
}

type Exchange = responsesapi.Exchange

type Client struct {
	llm.Adapter
	remote *primitives.RemoteClient
}

var _ llm.Adapter = (*Client)(nil)

// ResponsesConfig returns a fresh configuration for hosts with their own transport.
func (config Config) ResponsesConfig() (responsesapi.Config, error) {
	if strings.TrimSpace(config.APIKey) == "" {
		return responsesapi.Config{}, errors.New("OpenAI API key must be set")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(config.BaseURL), "/")
	if baseURL == "" {
		return responsesapi.Config{}, errors.New("OpenAI base URL must be set")
	}

	return responsesapi.Config{
		Endpoint: baseURL + "/responses",
		Headers: map[string][]string{
			"Authorization": {"Bearer " + config.APIKey},
			"Content-Type":  {"application/json"},
		},
		Trace:             config.Trace,
		MaxAttempts:       config.MaxAttempts,
		CacheKeyPlacement: responsesapi.CacheKeyPlacement{UsePromptCacheKeyField: true},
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
