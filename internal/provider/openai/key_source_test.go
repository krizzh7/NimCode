package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/nimcode/nimcode/internal/provider"
)

func TestKeySourcePerRequest(t *testing.T) {
	var mu sync.Mutex
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		sse(w, `{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	current := "first-key-value"
	c := newClient(t, srv, Options{KeySource: func() (string, error) { return current, nil }})
	for _, k := range []string{"first-key-value", "second-key-value"} {
		current = k
		s, err := c.Chat(context.Background(), provider.Request{Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := drain(t, s); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auths) != 2 || auths[0] != "Bearer first-key-value" || auths[1] != "Bearer second-key-value" {
		t.Fatalf("authorization headers: %v", auths)
	}
}

func TestKeySourceErrorAbortsBeforeRequest(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		sse(w, `{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}]}`, `[DONE]`)
	}))
	defer srv.Close()
	c := newClient(t, srv, Options{KeySource: func() (string, error) { return "", errors.New("no usable key") }})
	if _, err := c.Chat(context.Background(), provider.Request{Model: "m"}); err == nil {
		t.Fatal("expected key source error")
	}
	if hits != 0 {
		t.Fatalf("request was sent despite key error: %d", hits)
	}
}
