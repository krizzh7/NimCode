package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
)

func sse(w http.ResponseWriter, payloads ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	for _, p := range payloads {
		fmt.Fprintf(w, "data: %s\n\n", p)
		if fl != nil {
			fl.Flush()
		}
	}
}

func newClient(t *testing.T, srv *httptest.Server, opt Options) *Client {
	t.Helper()
	if opt.Name == "" {
		opt.Name = "test"
	}
	opt.BaseURL = srv.URL
	c, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func chat(t *testing.T, c *Client) provider.Stream {
	t.Helper()
	s, err := c.Chat(context.Background(), provider.Request{Model: "m", Messages: []conv.Message{{Role: conv.RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// drain reads a stream to completion.
func drain(t *testing.T, s provider.Stream) (text string, deltas []provider.ToolDelta, usage *provider.Usage, err error) {
	t.Helper()
	var b strings.Builder
	for {
		ev, e := s.Recv()
		if errors.Is(e, io.EOF) {
			return b.String(), deltas, usage, nil
		}
		if e != nil {
			return b.String(), deltas, usage, e
		}
		b.WriteString(ev.Text)
		deltas = append(deltas, ev.ToolDeltas...)
		if ev.Usage != nil {
			usage = ev.Usage
		}
	}
}

func TestTextStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"content":"hello "}}]}`,
			`{"choices":[{"delta":{"content":"world"},"finish_reason":"stop"}]}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()
	text, _, _, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if err != nil {
		t.Fatal(err)
	}
	if text != "hello world" {
		t.Fatalf("text %q", text)
	}
}

func TestToolCallAccumulation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"write_file","arguments":"{\"path\":\"a"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":".txt\",\"content\":\"x\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()
	_, deltas, _, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if err != nil {
		t.Fatal(err)
	}
	acc := newToolAccForTest()
	for _, d := range deltas {
		acc.add(d)
	}
	calls := acc.calls()
	if len(calls) != 1 {
		t.Fatalf("calls: %+v", calls)
	}
	c := calls[0]
	if c.ID != "call_1" || c.Name != "write_file" || c.Arguments != `{"path":"a.txt","content":"x"}` {
		t.Fatalf("accumulated: %+v", c)
	}
}

func TestMultipleToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read_file","arguments":"{}"}},{"index":1,"id":"b","function":{"name":"git_status","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()
	_, deltas, _, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if err != nil {
		t.Fatal(err)
	}
	acc := newToolAccForTest()
	for _, d := range deltas {
		acc.add(d)
	}
	calls := acc.calls()
	if len(calls) != 2 || calls[0].Name != "read_file" || calls[1].Name != "git_status" {
		t.Fatalf("calls: %+v", calls)
	}
}

func TestInterruptedStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No [DONE] and no finish_reason: the connection just ends.
		sse(w, `{"choices":[{"delta":{"content":"partial"}}]}`)
	}))
	defer srv.Close()
	text, _, _, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected unexpected EOF, got %v", err)
	}
	if text != "partial" {
		t.Fatalf("partial text lost: %q", text)
	}
}

func TestMalformedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{not json`)
	}))
	defer srv.Close()
	_, _, _, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if err == nil || !strings.Contains(err.Error(), "malformed provider response") {
		t.Fatalf("got %v", err)
	}
}

func TestRetryOn429ThenSuccess(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"message":"slow down"}}`)
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	var retries atomic.Int32
	c := newClient(t, srv, Options{MaxRetries: 3, OnRetry: func() { retries.Add(1) }})
	text, _, _, err := drain(t, chat(t, c))
	if err != nil {
		t.Fatal(err)
	}
	if text != "ok" || retries.Load() != 1 {
		t.Fatalf("text=%q retries=%d", text, retries.Load())
	}
}

func TestRetryExhaustedOn500(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		io.WriteString(w, "boom")
	}))
	defer srv.Close()
	_, err := newClient(t, srv, Options{MaxRetries: 2}).Chat(context.Background(), provider.Request{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	var api *APIError
	if !errors.As(err, &api) || api.Status != 500 {
		t.Fatalf("got %v", err)
	}
}

func TestCancellation(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(block)
	ctx, cancel := context.WithCancel(context.Background())
	c := newClient(t, srv, Options{})
	s, err := c.Chat(ctx, provider.Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err = s.Recv()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestUsageExtraction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()
	_, _, usage, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if err != nil {
		t.Fatal(err)
	}
	if usage == nil || usage.InputTokens != 11 || usage.OutputTokens != 7 || usage.TotalTokens != 18 {
		t.Fatalf("usage: %+v", usage)
	}
}

func TestNonStreamingJSONResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"content":"whole answer"}}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`)
	}))
	defer srv.Close()
	text, _, usage, err := drain(t, chat(t, newClient(t, srv, Options{})))
	if err != nil || text != "whole answer" || usage == nil || usage.TotalTokens != 3 {
		t.Fatalf("text=%q usage=%+v err=%v", text, usage, err)
	}
}

func TestAuthHeaderAndPayload(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		sse(w, `{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	c := newClient(t, srv, Options{APIKey: "sk-secret-value-123456"})
	if _, _, _, err := drain(t, chat(t, c)); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sk-secret-value-123456" {
		t.Fatalf("auth header %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"stream":true`) || !strings.Contains(gotBody, `"model":"m"`) {
		t.Fatalf("payload: %s", gotBody)
	}
}

func TestToolDowngradeOn400(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		if strings.Contains(string(b), `"tools"`) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"tools are not supported"}}`)
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"plain"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	c := newClient(t, srv, Options{})
	defs := []provider.ToolDef{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}}
	s, err := c.Chat(context.Background(), provider.Request{Model: "m", Tools: defs})
	if err != nil {
		t.Fatal(err)
	}
	text, _, _, err := drain(t, s)
	if err != nil || text != "plain" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	if len(bodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(bodies))
	}
	if c.Capabilities().Tools {
		t.Fatal("tools should be downgraded after a 400")
	}
}

func TestEmptyStreamStillEnds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `[DONE]`)
	}))
	defer srv.Close()
	if _, _, _, err := drain(t, chat(t, newClient(t, srv, Options{}))); err != nil {
		t.Fatal(err)
	}
}

// newToolAccForTest mirrors the accumulation the agent performs on deltas.
func newToolAccForTest() *toolAccForTest {
	return &toolAccForTest{by: map[int]*provider.ToolDelta{}}
}

type toolAccForTest struct {
	order []int
	by    map[int]*provider.ToolDelta
}

func (a *toolAccForTest) add(d provider.ToolDelta) {
	cur, ok := a.by[d.Index]
	if !ok {
		cur = &provider.ToolDelta{Index: d.Index}
		a.by[d.Index] = cur
		a.order = append(a.order, d.Index)
	}
	if d.ID != "" {
		cur.ID = d.ID
	}
	cur.Name += d.Name
	cur.Arguments += d.Arguments
}

func (a *toolAccForTest) calls() []provider.ToolDelta {
	var out []provider.ToolDelta
	for _, i := range a.order {
		out = append(out, *a.by[i])
	}
	return out
}
