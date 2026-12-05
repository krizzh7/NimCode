// Package mcp implements a Model Context Protocol client over a JSON-RPC
// transport (stdio or any io.ReadWriteCloser).
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// ProtocolVersion is the MCP revision this client speaks.
const ProtocolVersion = "2024-11-05"

// Tool is one tool advertised by an MCP server.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// ServerInfo identifies the connected server.
type ServerInfo struct {
	Name    string
	Version string
}

// RPCError is a JSON-RPC error returned by the server.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("mcp error %d: %s", e.Code, e.Message) }

// Client is a single MCP connection. Requests are serialized because the
// transport is a single stream.
type Client struct {
	rw    io.ReadWriteCloser
	reqMu sync.Mutex
	idMu  sync.Mutex
	next  int
}

// New wraps a transport.
func New(rw io.ReadWriteCloser) *Client { return &Client{rw: rw} }

// Close closes the transport.
func (c *Client) Close() error { return c.rw.Close() }

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int            `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *RPCError       `json:"error"`
}

// Initialize performs the MCP handshake.
func (c *Client) Initialize(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	raw, err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "nimcode", "version": "3.1"},
	})
	if err != nil {
		return info, err
	}
	var res struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return info, err
	}
	info.Name, info.Version = res.ServerInfo.Name, res.ServerInfo.Version
	if err := c.notify("notifications/initialized", nil); err != nil {
		return info, err
	}
	return info, nil
}

// ListTools returns the server's tools.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	raw, err := c.request(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// CallTool invokes a tool and returns its concatenated text content and
// whether the server marked the result as an error.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	raw, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", false, err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, err
	}
	var text string
	for _, part := range res.Content {
		if part.Type == "text" {
			text += part.Text
		}
	}
	return text, res.IsError, nil
}

func (c *Client) notify(method string, params any) error {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return json.NewEncoder(c.rw).Encode(msg)
}

func (c *Client) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.reqMu.Lock()
	defer c.reqMu.Unlock()
	c.idMu.Lock()
	c.next++
	id := c.next
	c.idMu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	type readResult struct {
		raw json.RawMessage
		err error
	}
	ch := make(chan readResult, 1)
	// The write itself can block on a stream transport, so it must also be
	// under context control.
	go func() {
		if err := json.NewEncoder(c.rw).Encode(msg); err != nil {
			ch <- readResult{err: err}
			return
		}
		var resp response
		if err := json.NewDecoder(c.rw).Decode(&resp); err != nil {
			ch <- readResult{err: err}
			return
		}
		if resp.Error != nil {
			ch <- readResult{err: resp.Error}
			return
		}
		ch <- readResult{raw: resp.Result}
	}()
	select {
	case <-ctx.Done():
		_ = c.rw.Close() // unblock the reader
		return nil, ctx.Err()
	case r := <-ch:
		return r.raw, r.err
	}
}
