package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndFlagOverride(t *testing.T) {
	ws := t.TempDir()
	cfg, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), Overrides{
		Workspace: &ws,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "nvidia" {
		t.Fatalf("provider %s", cfg.Provider)
	}
	if cfg.BaseURL != Presets["nvidia"].BaseURL {
		t.Fatalf("base %s", cfg.BaseURL)
	}
	if cfg.APIKeyEnv != "NVIDIA_API_KEY" {
		t.Fatalf("key env %s", cfg.APIKeyEnv)
	}
	if cfg.MaxSteps != 20 {
		t.Fatalf("steps %d", cfg.MaxSteps)
	}
	if cfg.Theme != "obsidian" {
		t.Fatalf("theme %s", cfg.Theme)
	}
	model := "custom-model"
	cfg, err = Load(filepath.Join(t.TempDir(), "missing.yaml"), Overrides{
		Workspace: &ws,
		Model:     &model,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "custom-model" {
		t.Fatalf("flag did not override model: %s", cfg.Model)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	ws := t.TempDir()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "provider: openai\nmodel: from-file\nworkspace: " + ws + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIMCODE_MODEL", "from-env")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "from-env" {
		t.Fatalf("env should override file, got %s", cfg.Model)
	}
	if cfg.Provider != "openai" {
		t.Fatalf("provider %s", cfg.Provider)
	}
}

func TestRejectsAPIKeyInFile(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "provider: openai\nmodel: gpt-4o-mini\napi_key: sk-abcdefghijklmnopqrstuvwxyz\nworkspace: " + ws + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path, Overrides{})
	if err == nil || !contains(err.Error(), "api_key") {
		t.Fatalf("expected rejection, got %v", err)
	}
}

func TestRejectsBroadWorkspace(t *testing.T) {
	root := "/"
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), Overrides{Workspace: &root})
	if err == nil {
		t.Fatal("expected workspace rejection")
	}
}

func TestFlagOverridesEnv(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("NIMCODE_MODEL", "from-env")
	model := "from-flag"
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"), Overrides{Workspace: &ws, Model: &model})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "from-flag" {
		t.Fatalf("got %s", cfg.Model)
	}
}

func TestAPIKeyNotReadFromFile(t *testing.T) {
	ws := t.TempDir()
	t.Setenv("NVIDIA_API_KEY", "")
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yaml"), Overrides{Workspace: &ws})
	if err != nil {
		t.Fatal(err)
	}
	_, err = cfg.APIKey()
	if err == nil {
		t.Fatal("expected empty key error")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestRejectsNestedSecretInFile(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "provider: openai\nmodel: gpt-4o-mini\nworkspace: " + ws + "\ndocker:\n  password: hunter2hunter2\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path, Overrides{})
	if err == nil || !contains(err.Error(), "password") {
		t.Fatalf("nested secret accepted: %v", err)
	}
}

func TestAPIKeyEnvIsAllowed(t *testing.T) {
	ws := t.TempDir()
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := "provider: openai\nmodel: gpt-4o-mini\napi_key_env: MY_KEY\nworkspace: " + ws + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatalf("api_key_env should be allowed: %v", err)
	}
	if cfg.APIKeyEnv != "MY_KEY" {
		t.Fatalf("api key env: %s", cfg.APIKeyEnv)
	}
}
