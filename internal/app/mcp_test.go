package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/tools"
)

// TestMain lets the test binary act as a stdio MCP server when re-executed.
func TestMain(m *testing.M) {
	if os.Getenv("NIMCODE_FAKE_MCP") == "1" {
		fakeMCPServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeMCPServer() {
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for {
		var req map[string]any
		if err := dec.Decode(&req); err != nil {
			return
		}
		id, hasID := req["id"]
		if !hasID {
			continue // notification
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": id}
		switch req["method"] {
		case "initialize":
			resp["result"] = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "fake-mcp", "version": "1"}}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []any{map[string]any{
				"name": "echo", "description": "Echo text",
				"inputSchema": map[string]any{
					"type":       "object",
					"properties": map[string]any{"text": map[string]any{"type": "string"}},
					"required":   []any{"text"},
				},
			}}}
		case "tools/call":
			params, _ := req["params"].(map[string]any)
			args, _ := params["arguments"].(map[string]any)
			text, _ := args["text"].(string)
			resp["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo:" + text}}}
		default:
			resp["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

func TestMCPServerEndToEnd(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	cfg.MCP = config.MCPConfig{Servers: map[string]config.MCPServerConfig{
		"fake": {Command: os.Args[0], Env: map[string]string{"NIMCODE_FAKE_MCP": "1"}},
	}}
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	found := false
	for _, d := range a.Exec.Definitions() {
		if d.Name == "fake_echo" {
			found = true
			if !strings.Contains(d.Description, "MCP server: fake") {
				t.Fatalf("description lacks provenance: %q", d.Description)
			}
		}
	}
	if !found {
		t.Fatal("MCP tool was not registered")
	}
	out := a.Exec.Execute(context.Background(), tools.Call{ID: "m1", Name: "fake_echo", Arguments: `{"text":"hi"}`})
	if out.Err != nil || !strings.Contains(out.Result.Output, "echo:hi") {
		t.Fatalf("outcome: %+v", out)
	}
	// The same schema validation applies to MCP tools.
	bad := a.Exec.Execute(context.Background(), tools.Call{ID: "m2", Name: "fake_echo", Arguments: `{"nope":1}`})
	if bad.Err == nil {
		t.Fatal("MCP tool bypassed schema validation")
	}
}

func TestMCPRuntimeAddRemoveAndPersistence(t *testing.T) {
	ctx := context.Background()
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(ctx, cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"NIMCODE_FAKE_MCP": "1"}
	if err := a.AddMCPServer(ctx, "dyn", os.Args[0], nil, env); err != nil {
		t.Fatal(err)
	}
	out := a.Exec.Execute(ctx, tools.Call{ID: "d1", Name: "dyn_echo", Arguments: `{"text":"x"}`})
	if out.Err != nil || !strings.Contains(out.Result.Output, "echo:x") {
		t.Fatalf("runtime tool: %+v", out)
	}
	if err := a.AddMCPServer(ctx, "dyn", os.Args[0], nil, env); err == nil {
		t.Fatal("duplicate server accepted")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}

	// A new session with the same data directory restores the server.
	a2, err := New(ctx, cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	restored := false
	for _, name := range a2.MCPServers() {
		if name == "dyn" {
			restored = true
		}
	}
	if !restored {
		t.Fatalf("server not restored: %v", a2.MCPServers())
	}
	if err := a2.RemoveMCPServer("dyn"); err != nil {
		t.Fatal(err)
	}
	out = a2.Exec.Execute(ctx, tools.Call{ID: "d2", Name: "dyn_echo", Arguments: `{}`})
	if out.Err == nil {
		t.Fatal("tool remained registered after removal")
	}
}

func TestMCPHTTPServerFromConfig(t *testing.T) {
	var mu sync.Mutex
	auth := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		resp := map[string]any{"jsonrpc": "2.0", "id": req["id"]}
		switch req["method"] {
		case "initialize":
			resp["result"] = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "http-mcp", "version": "1"}}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "e", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			resp["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "remote-hello"}}}
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()
	t.Setenv("REMOTE_MCP_TOKEN", "tok-remote")
	cfg := testConfig(t, "http://127.0.0.1:1")
	cfg.MCP = config.MCPConfig{Servers: map[string]config.MCPServerConfig{
		"remote": {URL: srv.URL, TokenEnv: "REMOTE_MCP_TOKEN"},
	}}
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	out := a.Exec.Execute(context.Background(), tools.Call{ID: "h1", Name: "remote_echo", Arguments: `{}`})
	if out.Err != nil || !strings.Contains(out.Result.Output, "remote-hello") {
		t.Fatalf("HTTP MCP tool: %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if auth != "Bearer tok-remote" {
		t.Fatalf("bearer token not attached: %q", auth)
	}
}
