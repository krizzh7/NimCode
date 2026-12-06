package app

import (
	"testing"
)

func TestAnthropicProviderSelection(t *testing.T) {
	cfg := testConfig(t, "https://api.anthropic.com/v1")
	cfg.Provider = "anthropic"
	cfg.Model = "claude-test-model"
	cfg.APIKeyEnv = "ANTHROPIC_API_KEY"
	p, err := BuildProvider(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "anthropic" {
		t.Fatalf("name: %s", p.Name())
	}
	if p.BaseURL() != "https://api.anthropic.com/v1" {
		t.Fatalf("base url: %s", p.BaseURL())
	}
	caps := p.Capabilities()
	if !caps.Streaming || !caps.Tools || caps.Structured {
		t.Fatalf("capabilities: %+v", caps)
	}
	// Per-stage Anthropic routing is rejected explicitly rather than silently
	// producing a broken OpenAI-style client.
	if _, err := cfg.RequestTimeoutDuration(); err != nil {
		t.Fatal(err)
	}
}
