package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// HTTPTransport adapts MCP's Streamable HTTP transport to the stream
// interface used by Client. Each written JSON-RPC message becomes one POST;
// responses are buffered for the next Read. Token, when set, is sent as a
// bearer credential and is never logged.
type HTTPTransport struct {
	URL    string
	Token  string
	Client *http.Client

	mu        sync.Mutex
	pending   bytes.Buffer // request bytes not yet terminated by a newline
	incoming  bytes.Buffer // response bytes for the next Read
	sessionID string
}

// Write sends every complete JSON-RPC message in p.
func (h *HTTPTransport) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending.Write(p)
	for {
		data := h.pending.Bytes()
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := append([]byte(nil), data[:i]...)
		h.pending.Next(i + 1)
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := h.post(line); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func (h *HTTPTransport) post(payload []byte) error {
	var msg map[string]any
	hasID := false
	if json.Unmarshal(payload, &msg) == nil {
		_, hasID = msg["id"]
	}
	req, err := http.NewRequest(http.MethodPost, h.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	if h.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", h.sessionID)
	}
	client := h.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		h.sessionID = sid
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusAccepted || len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := string(body)
		if len(detail) > 300 {
			detail = detail[:300]
		}
		return &HTTPError{Status: resp.StatusCode, Detail: strings.TrimSpace(detail)}
	}
	if !hasID {
		// Notifications have no response; never buffer one for the next
		// request to consume.
		return nil
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		data := lastSSEData(body)
		if data == "" {
			return fmt.Errorf("MCP HTTP stream ended without a data event")
		}
		h.incoming.WriteString(data + "\n")
		return nil
	}
	h.incoming.Write(body)
	return nil
}

// Read returns buffered response bytes. Each client request reads exactly one
// response, so EOF between requests is expected.
func (h *HTTPTransport) Read(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.incoming.Len() == 0 {
		return 0, io.EOF
	}
	return h.incoming.Read(p)
}

// Close releases the transport. It does not revoke any token.
func (h *HTTPTransport) Close() error { return nil }

// HTTPError is a non-success MCP HTTP response.
type HTTPError struct {
	Status int
	Detail string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("MCP HTTP %d: %s", e.Status, e.Detail)
}

// SetToken replaces the bearer token for subsequent requests.
func (h *HTTPTransport) SetToken(token string) {
	h.mu.Lock()
	h.Token = token
	h.mu.Unlock()
}

// lastSSEData returns the payload of the last "data:" line in an SSE body.
func lastSSEData(body []byte) string {
	var last string
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(line, "data:") {
			last = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
	return last
}
