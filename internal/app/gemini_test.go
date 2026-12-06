package app

import "testing"

func TestGeminiProviderSelection(t *testing.T) {
	cfg := testConfig(t, "https://generativelanguage.googleapis.com/v1beta")
	cfg.Provider = "gemini"
	cfg.Model = "gemini-test-model"
	cfg.APIKeyEnv = "GEMINI_API_KEY"
	p, err := BuildProvider(cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "gemini" || p.BaseURL() != "https://generativelanguage.googleapis.com/v1beta" {
		t.Fatalf("provider: %s %s", p.Name(), p.BaseURL())
	}
	caps := p.Capabilities()
	if !caps.Streaming || !caps.Tools || caps.Structured {
		t.Fatalf("capabilities: %+v", caps)
	}
}
