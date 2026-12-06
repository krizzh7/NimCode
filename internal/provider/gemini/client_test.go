package gemini

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
)

func sse(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
	}
}

func collect(t *testing.T, s provider.Stream) (string, []provider.ToolDelta, provider.Usage, string) {
	t.Helper()
	defer s.Close()
	var text strings.Builder
	var deltas []provider.ToolDelta
	var usage provider.Usage
	finish := ""
	for {
		ev, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		text.WriteString(ev.Text)
		deltas = append(deltas, ev.ToolDeltas...)
		if ev.Usage != nil {
			usage.InputTokens += ev.Usage.InputTokens
			usage.OutputTokens += ev.Usage.OutputTokens
		}
		if ev.Finish != "" {
			finish = ev.Finish
		}
	}
	return text.String(), deltas, usage, finish
}

func TestStreamingTextHeadersAndPayload(t *testing.T) {
	var body map[string]any
	var key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("x-goog-api-key")
		json.NewDecoder(r.Body).Decode(&body)
		sse(w,
			`{"candidates":[{"content":{"parts":[{"text":"hello "}],"role":"model"}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"world"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":3,"totalTokenCount":10}}`,
		)
	}))
	defer srv.Close()
	c, err := New(Options{BaseURL: srv.URL + "/v1beta", APIKey: "gemini-key-123456789", Model: "gemini-test", HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Chat(context.Background(), provider.Request{
		Messages: []conv.Message{{Role: conv.RoleSystem, Content: "be brief"}, {Role: conv.RoleUser, Content: "hi"}},
		Tools:    []provider.ToolDef{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, _, usage, finish := collect(t, s)
	if text != "hello world" || finish != "stop" {
		t.Fatalf("text=%q finish=%q", text, finish)
	}
	if usage.InputTokens != 7 || usage.OutputTokens != 3 {
		t.Fatalf("usage: %+v", usage)
	}
	if key != "gemini-key-123456789" {
		t.Fatalf("api key header: %q", key)
	}
	sys := body["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)["text"]
	if sys != "be brief" {
		t.Fatalf("system instruction: %v", sys)
	}
	contents := body["contents"].([]any)
	if len(contents) != 1 || contents[0].(map[string]any)["role"] != "user" {
		t.Fatalf("contents: %+v", contents)
	}
	if _, ok := body["tools"]; !ok {
		t.Fatal("tools were not sent")
	}
}

func TestToolCallsAreIndexed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read_file","args":{"path":"a.go"}}},{"functionCall":{"name":"git_status","args":{}}}],"role":"model"},"finishReason":"STOP"}]}`)
	}))
	defer srv.Close()
	c, _ := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m", HTTP: srv.Client()})
	s, _ := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{{Role: conv.RoleUser, Content: "x"}}})
	_, deltas, _, _ := collect(t, s)
	if len(deltas) != 2 {
		t.Fatalf("deltas: %+v", deltas)
	}
	if deltas[0].Index != 0 || deltas[1].Index != 1 || deltas[0].ID == deltas[1].ID {
		t.Fatalf("indexes/ids: %+v", deltas)
	}
	if deltas[0].Name != "read_file" || !strings.Contains(deltas[0].Arguments, `"a.go"`) {
		t.Fatalf("first call: %+v", deltas[0])
	}
}

func TestToolResponseMappedByName(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		sse(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}],"role":"model"},"finishReason":"STOP"}]}`)
	}))
	defer srv.Close()
	c, _ := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m", HTTP: srv.Client()})
	s, err := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{
		{Role: conv.RoleUser, Content: "run"},
		{Role: conv.RoleAssistant, ToolCalls: []conv.ToolCall{{ID: "gem_1", Name: "run_bash", Arguments: `{"command":"ls"}`}}},
		{Role: conv.RoleTool, ToolCallID: "gem_1", Name: "run_bash", Content: "a.txt"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, s)
	contents := body["contents"].([]any)
	last := contents[len(contents)-1].(map[string]any)
	part := last["parts"].([]any)[0].(map[string]any)
	fr := part["functionResponse"].(map[string]any)
	if fr["name"] != "run_bash" {
		t.Fatalf("tool response not mapped by call id: %+v", fr)
	}
	if fr["response"].(map[string]any)["result"] != "a.txt" {
		t.Fatalf("tool result content: %+v", fr)
	}
}

func TestErrorDoesNotLeakKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"message":"API key not valid"}}`)
	}))
	defer srv.Close()
	key := "gemini-secret-abcdef123456"
	c, _ := New(Options{BaseURL: srv.URL, APIKey: key, Model: "m", HTTP: srv.Client(), MaxRetries: 1})
	_, err := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{{Role: conv.RoleUser, Content: "x"}}})
	if err == nil {
		t.Fatal("expected error")
	}
	var api *APIError
	if !errorsAs(err, &api) || api.Status != 403 {
		t.Fatalf("err: %v", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatal("key leaked")
	}
	if !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("no hint: %v", err)
	}
}

func errorsAs(err error, target **APIError) bool {
	e, ok := err.(*APIError)
	if ok {
		*target = e
	}
	return ok
}
