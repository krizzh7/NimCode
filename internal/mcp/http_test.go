package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPTransportLifecycle(t *testing.T) {
	var auth, session string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		session = r.Header.Get("Mcp-Session-Id")
		var req map[string]any
		json.NewDecoder(r.Body).Decode(&req)
		resp := map[string]any{"jsonrpc": "2.0", "id": req["id"]}
		switch req["method"] {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			resp["result"] = map[string]any{"protocolVersion": ProtocolVersion, "serverInfo": map[string]any{"name": "http-fake", "version": "2"}}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "e", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			resp["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "http-hello"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	tr := &HTTPTransport{URL: srv.URL, Token: "tok-123", Client: srv.Client()}
	c := New(tr)
	ctx := context.Background()
	info, err := c.Initialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "http-fake" || info.Version != "2" {
		t.Fatalf("server info: %+v", info)
	}
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools: %+v %v", tools, err)
	}
	text, isErr, err := c.CallTool(ctx, "echo", nil)
	if err != nil || isErr || text != "http-hello" {
		t.Fatalf("call: %q %v %v", text, isErr, err)
	}
	if auth != "Bearer tok-123" {
		t.Fatalf("authorization header: %q", auth)
	}
	if session != "sess-1" {
		t.Fatalf("session id was not echoed: %q", session)
	}
}

func TestHTTPTransportSSEAndErrors(t *testing.T) {
	sseBody := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte(sseBody))
	}))
	defer srv.Close()
	tr := &HTTPTransport{URL: srv.URL, Client: srv.Client()}
	if _, err := tr.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"x\"}\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, _ := tr.Read(buf)
	if got := string(buf[:n]); got != "{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n" {
		t.Fatalf("sse data: %q", got)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte("unauthorized"))
	}))
	defer bad.Close()
	tr = &HTTPTransport{URL: bad.URL, Client: bad.Client()}
	if _, err := tr.Write([]byte("{}\n")); err == nil {
		t.Fatal("HTTP 401 was not reported")
	}
}
