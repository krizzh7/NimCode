package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/providers"
)

func TestDiscoverModelsCaches(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"id":"m1"},{"id":"m2"}]}`))
	}))
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	list, cached, err := a.DiscoverModels(ctx)
	if err != nil || cached || len(list) != 2 || hits.Load() != 1 {
		t.Fatalf("first: %v cached=%v hits=%d err=%v", list, cached, hits.Load(), err)
	}
	list, cached, err = a.DiscoverModels(ctx)
	if err != nil || !cached || len(list) != 2 || hits.Load() != 1 {
		t.Fatalf("cached: %v cached=%v hits=%d err=%v", list, cached, hits.Load(), err)
	}
	found := false
	for _, m := range a.AvailableModels() {
		if m == "m1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("discovered models not merged: %v", a.AvailableModels())
	}
}

func TestDiscoverModelsOfflineFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, _, err := a.DiscoverModels(context.Background()); err == nil {
		t.Fatal("expected a discovery error")
	}
	// Validation still works from the configured list.
	if _, _, err := a.SwitchModelValidated(context.Background(), "configured-model", false); err == nil {
		t.Fatal("unknown model accepted")
	}
	if a.Cfg.Model == "configured-model" {
		t.Fatal("invalid model applied")
	}
}

func TestModelContextWindowPrecedence(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	cfg.ModelContextWindow = 64000
	cfg.ModelContextWindows = map[string]int{"special-model": 200000}
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if got := a.ModelContextWindow("special-model"); got != 200000 {
		t.Fatalf("per-model override: %d", got)
	}
	if got := a.ModelContextWindow("other-model"); got != 64000 {
		t.Fatalf("global fallback: %d", got)
	}
	if err := a.Providers.AddModel(cfg.Provider, providers.Model{ID: "registry-model", ContextWindow: 128000, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got := a.ModelContextWindow("registry-model"); got != 128000 {
		t.Fatalf("registry metadata: %d", got)
	}
	cfg.ModelContextWindow = 0
	if got := a.ModelContextWindow("unknown"); got != 0 {
		t.Fatalf("unknown model must be 0, got %d", got)
	}
}
