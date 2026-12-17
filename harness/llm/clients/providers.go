// Package clients provides the runtime's model clients.
package clients

import "github.com/viktordanov/uah-core/harness/llm/provider"

// Provider is the shared provider definition.
type Provider = provider.Definition

// DefaultProviders returns a fresh catalog in the runner's display order.
func DefaultProviders() []Provider { return provider.All() }
