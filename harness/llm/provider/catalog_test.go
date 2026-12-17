package provider_test

import (
	"slices"
	"testing"

	"github.com/viktordanov/uah-core/harness/llm/provider"
)

func TestCatalog(t *testing.T) {
	all, names := provider.All(), provider.Names()
	if !slices.Equal(names, []string{"openai", "openai-codex", "openrouter", "fireworks", "ollama"}) || len(all) != len(names) {
		t.Fatalf("unexpected provider order or count: %v, %v", all, names)
	}
	for i, p := range all {
		got, ok := provider.Lookup(p.Name)
		if !ok || p != got || p.BaseURL == "" || slices.Index(names, p.Name) < 0 {
			t.Fatalf("inconsistent provider %q", p.Name)
		}
		all[i].Name = "changed"
		if provider.All()[i] != p {
			t.Fatalf("edited shared definition for %q", p.Name)
		}
	}
	names[0] = "changed"
	if provider.Names()[0] != provider.OpenAI {
		t.Fatal("edited shared name list")
	}
	if _, ok := provider.Lookup("unknown"); ok {
		t.Fatal("unregistered provider")
	}
}
