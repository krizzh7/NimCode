package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nimcode/nimcode/internal/provider"
)

func TestStructuredOutputPayload(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		sse(w, `{"choices":[{"delta":{"content":"{}"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	c := newClient(t, srv, Options{})
	s, err := c.Chat(context.Background(), provider.Request{
		Model:          "m",
		ResponseFormat: map[string]any{"type": "json_object"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := drain(t, s); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"response_format"`) || !strings.Contains(body, `"json_object"`) {
		t.Fatalf("response_format missing from payload: %s", body)
	}
}

func TestStructuredOutputDowngrade(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "response_format") {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"response_format is not supported"}}`)
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"plain"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	c := newClient(t, srv, Options{})
	s, err := c.Chat(context.Background(), provider.Request{
		Model:          "m",
		ResponseFormat: map[string]any{"type": "json_object"},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, _, _, err := drain(t, s)
	if err != nil || text != "plain" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	if c.Capabilities().Structured {
		t.Fatal("structured capability not downgraded")
	}
	if n.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", n.Load())
	}
}
