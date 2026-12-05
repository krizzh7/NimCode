package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/mcp"
	"github.com/nimcode/nimcode/internal/permissions"
)

func TestMCPTokenRefresh(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "refresh-me" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(mcp.Token{AccessToken: "fresh", ExpiresIn: 3600})
	}))
	defer srv.Close()
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	store, err := mcp.OpenTokenStore(filepath.Join(cfg.DataDir(), "mcp-tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put("srv", mcp.Token{
		AccessToken: "stale", RefreshToken: "refresh-me", ClientID: "client",
		TokenEndpoint: srv.URL, ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	tok := a.mcpToken("srv")
	if tok.AccessToken != "fresh" {
		t.Fatalf("token not refreshed: %+v", tok)
	}
	reopened, _ := mcp.OpenTokenStore(filepath.Join(cfg.DataDir(), "mcp-tokens.json"))
	if saved, _ := reopened.Get("srv"); saved.AccessToken != "fresh" {
		t.Fatalf("refreshed token not persisted: %+v", saved)
	}
}
