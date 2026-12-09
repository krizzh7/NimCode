package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nimcode/nimcode/internal/provider"
)

func TestReasoningDeltasAreParsed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"choices":[{"delta":{"reasoning_content":"step one "}}]}`,
			`{"choices":[{"delta":{"reasoning":"step two"}}]}`,
			`{"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`,
			`[DONE]`,
		)
	}))
	defer srv.Close()
	c := newClient(t, srv, Options{})
	s, err := c.Chat(context.Background(), provider.Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, text string
	for {
		ev, err := s.Recv()
		if err != nil {
			break
		}
		reasoning += ev.Reasoning
		text += ev.Text
	}
	if reasoning != "step one step two" {
		t.Fatalf("reasoning: %q", reasoning)
	}
	if text != "answer" {
		t.Fatalf("text: %q", text)
	}
}
