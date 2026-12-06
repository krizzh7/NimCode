package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/mcp"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/tools"
)

func TestMCP401RefreshAndRetry(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(mcp.Token{AccessToken: "fresh-token", ExpiresIn: 3600})
	}))
	defer tokenSrv.Close()

	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		if req["method"] == "tools/call" && r.Header.Get("Authorization") != "Bearer fresh-token" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte("token revoked"))
			return
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req["id"]}
		switch req["method"] {
		case "initialize":
			resp["result"] = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "reauth", "version": "1"}}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "e", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			resp["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "after-refresh"}}}
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer mcpSrv.Close()

	cfg := testConfig(t, "http://127.0.0.1:1")
	cfg.MCP = config.MCPConfig{Servers: map[string]config.MCPServerConfig{"srv": {URL: mcpSrv.URL}}}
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
		AccessToken: "stale", RefreshToken: "refresh", ClientID: "c",
		TokenEndpoint: tokenSrv.URL, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	out := a.Exec.Execute(context.Background(), tools.Call{ID: "r1", Name: "srv_echo", Arguments: `{}`})
	if out.Err != nil || !strings.Contains(out.Result.Output, "after-refresh") {
		t.Fatalf("401 was not recovered: %+v", out)
	}
	reopened, err := mcp.OpenTokenStore(filepath.Join(cfg.DataDir(), "mcp-tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := reopened.Get("srv")
	if saved.AccessToken != "fresh-token" {
		t.Fatalf("refreshed token not stored: %+v", saved)
	}
}
