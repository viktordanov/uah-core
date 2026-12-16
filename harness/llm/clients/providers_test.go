package clients

import "testing"

func TestDefaultProviders(t *testing.T) {
	builtins := DefaultProviders()
	for i, p := range builtins {
		want := p.Name == "openai" || p.Name == "openai-codex"
		if p.Priority != want || p.WebSearch != want || p.RemoteCompaction != want {
			t.Errorf("unexpected capabilities for %s: %+v", p.Name, p)
		}
		builtins[i].BaseURL = "http://localhost:9000"
		if DefaultProviders()[i] != p {
			t.Fatalf("local customization changed defaults for %s", p.Name)
		}
	}
}
