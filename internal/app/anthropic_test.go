package app

import (
	"testing"

	"github.com/nimcode/nimcode/internal/metrics"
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
	// Per-stage routing uses the native adapter too; the stage supplies the
	// model before the request. Use a different session provider so the
	// preset branch is exercised.
	cfg.Provider = "nvidia"
	a := &App{Cfg: cfg, Metrics: metrics.New()}
	stage, err := a.resolveProvider("anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if stage.Name() != "anthropic" {
		t.Fatalf("stage provider: %s", stage.Name())
	}
	stage.SetModel("claude-stage-model")
	if stage.Model() != "claude-stage-model" {
		t.Fatalf("stage model: %s", stage.Model())
	}
}
