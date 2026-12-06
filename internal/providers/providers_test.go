package providers

import (
	"context"
	"errors"
	"testing"
	"time"
)

func setup(t *testing.T) *Registry {
	t.Helper()
	r := New()
	if err := r.Register(Provider{ID: "openai", Name: "OpenAI", Type: "openai-compatible", Endpoint: "https://api.openai.com/v1"}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegisterAndList(t *testing.T) {
	r := setup(t)
	if err := r.Register(Provider{ID: "openai"}); err == nil {
		t.Fatal("duplicate provider accepted")
	}
	if err := r.Register(Provider{ID: "bad id"}); err == nil {
		t.Fatal("invalid id accepted")
	}
	r.Register(Provider{ID: "nvidia", Name: "NVIDIA NIM", Endpoint: "https://integrate.api.nvidia.com/v1"})
	list := r.List()
	if len(list) != 2 || list[0].ID != "nvidia" || list[1].ID != "openai" {
		t.Fatalf("list: %+v", list)
	}
	got, ok := r.Get("nvidia")
	if !ok || got.Endpoint != "https://integrate.api.nvidia.com/v1" {
		t.Fatalf("get: %+v", got)
	}
	if err := r.Remove("nvidia"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("nvidia"); ok {
		t.Fatal("removed provider still present")
	}
	if err := r.Remove("nvidia"); err == nil {
		t.Fatal("double remove accepted")
	}
}

func TestKeysAndSelection(t *testing.T) {
	r := setup(t)
	if err := r.AddKey("openai", KeyProfile{ID: "k1", CredentialRef: "cred.k1", Priority: 10}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddKey("openai", KeyProfile{ID: "k2", CredentialRef: "cred.k2", Priority: 5}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddKey("openai", KeyProfile{ID: "k1", CredentialRef: "x"}); err == nil {
		t.Fatal("duplicate key accepted")
	}
	if err := r.AddKey("openai", KeyProfile{ID: "k3"}); err == nil {
		t.Fatal("key without credential ref accepted")
	}
	if err := r.AddKey("missing", KeyProfile{ID: "k", CredentialRef: "c"}); err == nil {
		t.Fatal("key on missing provider accepted")
	}
	now := time.Now()
	k, err := r.SelectKey("openai", StrategyPriority, "", now)
	if err != nil || k.ID != "k2" {
		t.Fatalf("priority: %+v %v", k, err)
	}
	// Round-robin rotates deterministically.
	seen := map[string]int{}
	for i := 0; i < 4; i++ {
		k, err := r.SelectKey("openai", StrategyRoundRobin, "", now)
		if err != nil {
			t.Fatal(err)
		}
		seen[k.ID]++
	}
	if seen["k1"] != 2 || seen["k2"] != 2 {
		t.Fatalf("round-robin: %v", seen)
	}
	// User-selected requires an eligible preferred key.
	if _, err := r.SelectKey("openai", StrategyUserSelected, "k1", now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SelectKey("openai", StrategyUserSelected, "", now); err == nil {
		t.Fatal("missing preferred key accepted")
	}
	if _, err := r.SelectKey("openai", StrategyUserSelected, "nope", now); err == nil {
		t.Fatal("ineligible preferred key accepted")
	}
}

func TestHealthAndFailover(t *testing.T) {
	r := setup(t)
	r.AddKey("openai", KeyProfile{ID: "k1", CredentialRef: "c1"})
	now := time.Now()
	// 429 sets a cooldown and excludes the key until Retry-After passes.
	if err := r.RecordResult("openai", "k1", Outcome{HTTPStatus: 429, RetryAfter: time.Minute, Now: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.SelectKey("openai", StrategyPriority, "", now); err == nil {
		t.Fatal("rate-limited key selected")
	}
	if _, err := r.SelectKey("openai", StrategyPriority, "", now.Add(2*time.Minute)); err != nil {
		t.Fatalf("cooldown did not expire: %v", err)
	}
	// 401 invalidates the key permanently.
	r.RecordResult("openai", "k1", Outcome{HTTPStatus: 401, Now: now})
	if _, err := r.SelectKey("openai", StrategyPriority, "", now.Add(time.Hour)); err == nil {
		t.Fatal("invalid key selected")
	}
	if h := r.Health("openai"); h != HealthUnavailable {
		t.Fatalf("health: %s", h)
	}
	// A fresh key restores availability; server errors do not invalidate it.
	r.AddKey("openai", KeyProfile{ID: "k2", CredentialRef: "c2"})
	r.RecordResult("openai", "k2", Outcome{HTTPStatus: 503})
	if _, err := r.SelectKey("openai", StrategyPriority, "", now); err != nil {
		t.Fatalf("server error wrongly invalidated a key: %v", err)
	}
	if h := r.Health("openai"); h != HealthDegraded {
		t.Fatalf("one invalid key should degrade the provider: %s", h)
	}
	// Disabled keys are excluded.
	r.SetKeyEnabled("openai", "k2", false)
	if err := r.SetKeyEnabled("openai", "k2", true); err != nil {
		t.Fatal(err)
	}
	// Usage accounting.
	r.RecordResult("openai", "k2", Outcome{InputTokens: 10, OutputTokens: 4})
	keys := r.Keys("openai")
	for _, k := range keys {
		if k.ID == "k2" && (k.InputTokens != 10 || k.OutputTokens != 4) {
			t.Fatalf("usage: %+v", k)
		}
	}
	if err := r.RecordResult("openai", "missing", Outcome{}); err == nil {
		t.Fatal("result for missing key accepted")
	}
}

func TestModelsAndCopies(t *testing.T) {
	r := setup(t)
	if err := r.AddModel("openai", Model{ID: "gpt-x", ContextWindow: 128000, Capabilities: map[Capability]bool{CapTools: true}}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddModel("openai", Model{ID: "gpt-x"}); err == nil {
		t.Fatal("duplicate model accepted")
	}
	if err := r.AddModel("missing", Model{ID: "m"}); err == nil {
		t.Fatal("model on missing provider accepted")
	}
	models := r.Models("openai")
	if len(models) != 1 || !models[0].Supports(CapTools) || models[0].Supports(CapVision) {
		t.Fatalf("models: %+v", models)
	}
	models[0].Capabilities[CapTools] = false
	if again := r.Models("openai"); !again[0].Supports(CapTools) {
		t.Fatal("model metadata was mutated through a copy")
	}
	keys := r.Keys("openai")
	if len(keys) != 0 {
		t.Fatalf("unexpected keys: %+v", keys)
	}
	_ = errors.New("")
}

func TestKeyConnectivityCheck(t *testing.T) {
	r := setup(t)
	r.AddKey("openai", KeyProfile{ID: "k1", CredentialRef: "vault.openai.1"})
	var seen KeyProfile
	if err := r.TestKey(context.Background(), "openai", "k1", func(_ context.Context, k KeyProfile) error {
		seen = k
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen.CredentialRef != "vault.openai.1" {
		t.Fatalf("checker did not receive the profile: %+v", seen)
	}
	keys := r.Keys("openai")
	if keys[0].Health != KeyHealthy {
		t.Fatalf("health: %s", keys[0].Health)
	}
	boom := errors.New("connection refused")
	if err := r.TestKey(context.Background(), "openai", "k1", func(context.Context, KeyProfile) error { return boom }); err == nil {
		t.Fatal("checker error was not returned")
	}
	keys = r.Keys("openai")
	if keys[0].Failures != 1 {
		t.Fatalf("failure not recorded: %+v", keys[0])
	}
	if err := r.TestKey(context.Background(), "openai", "missing", func(context.Context, KeyProfile) error { return nil }); err == nil {
		t.Fatal("missing key accepted")
	}
	if err := r.TestKey(context.Background(), "openai", "k1", nil); err == nil {
		t.Fatal("nil checker accepted")
	}
}
