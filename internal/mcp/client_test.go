package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"
)

// fakeServer answers initialize, tools/list, and tools/call over a pipe.
func fakeServer(t *testing.T, conn net.Conn, failCall bool) {
	t.Helper()
	go func() {
		defer conn.Close()
		dec := json.NewDecoder(conn)
		enc := json.NewEncoder(conn)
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
				resp["result"] = map[string]any{"protocolVersion": ProtocolVersion, "serverInfo": map[string]any{"name": "fake", "version": "1.2"}}
			case "tools/list":
				resp["result"] = map[string]any{"tools": []any{map[string]any{"name": "echo", "description": "Echo text", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}}}
			case "tools/call":
				if failCall {
					resp["error"] = map[string]any{"code": -32000, "message": "tool exploded"}
				} else {
					resp["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "hello"}}, "isError": false}
				}
			default:
				resp["error"] = map[string]any{"code": -32601, "message": "method not found"}
			}
			if err := enc.Encode(resp); err != nil {
				return
			}
		}
	}()
}

func TestClientLifecycle(t *testing.T) {
	c1, c2 := net.Pipe()
	fakeServer(t, c2, false)
	c := New(c1)
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := c.Initialize(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "fake" || info.Version != "1.2" {
		t.Fatalf("server info: %+v", info)
	}
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools: %+v %v", tools, err)
	}
	text, isErr, err := c.CallTool(ctx, "echo", map[string]any{"text": "hi"})
	if err != nil || isErr || text != "hello" {
		t.Fatalf("call: %q %v %v", text, isErr, err)
	}
}

func TestRPCError(t *testing.T) {
	c1, c2 := net.Pipe()
	fakeServer(t, c2, true)
	c := New(c1)
	defer c.Close()
	ctx := context.Background()
	if _, err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	_, _, err := c.CallTool(ctx, "echo", nil)
	var rpc *RPCError
	if !errors.As(err, &rpc) || rpc.Code != -32000 {
		t.Fatalf("err: %v", err)
	}
}

func TestCancellation(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close() // no server: the request blocks
	c := New(c1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := c.request(ctx, "tools/list", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancellation did not unblock the request")
	}
}
