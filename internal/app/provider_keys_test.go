package app

import (
	"context"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/providers"
)

func TestKeySourceUsesRegistryAndVault(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	t.Setenv("NIMCODE_TEST_KEY", "env-secret")
	cfg.APIKeyEnv = "NIMCODE_TEST_KEY"
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	src := a.keySource()
	if got, err := src(); err != nil || got != "env-secret" {
		t.Fatalf("env key: %q %v", got, err)
	}
	if err := a.Credentials.Put("provider.custom", "vault-secret"); err != nil {
		t.Fatal(err)
	}
	if err := a.Providers.AddKey(cfg.Provider, providers.KeyProfile{ID: "vault", CredentialRef: "provider.custom", Priority: 1}); err != nil {
		t.Fatal(err)
	}
	if got, err := src(); err != nil || got != "vault-secret" {
		t.Fatalf("vault key should win by priority: %q %v", got, err)
	}
	// An invalid key is skipped and the next one is selected.
	if err := a.Providers.RecordResult(cfg.Provider, "vault", providers.Outcome{HTTPStatus: 401}); err != nil {
		t.Fatal(err)
	}
	if got, err := src(); err != nil || got != "env-secret" {
		t.Fatalf("failover: %q %v", got, err)
	}
	// Missing environment value is a clear error.
	if err := a.Providers.RemoveKey(cfg.Provider, "vault"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIMCODE_TEST_KEY", "")
	if _, err := src(); err == nil || !strings.Contains(err.Error(), "NIMCODE_TEST_KEY") {
		t.Fatalf("missing key error: %v", err)
	}
}
