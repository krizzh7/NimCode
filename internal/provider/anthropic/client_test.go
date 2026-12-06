package anthropic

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

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", e)
	}
}

func collect(t *testing.T, s provider.Stream) (string, map[int]*provider.ToolDelta, provider.Usage, string) {
	t.Helper()
	defer s.Close()
	var text strings.Builder
	var usage provider.Usage
	finish := ""
	calls := map[int]*provider.ToolDelta{}
	for {
		ev, err := s.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		text.WriteString(ev.Text)
		if ev.Usage != nil {
			usage.InputTokens += ev.Usage.InputTokens
			usage.OutputTokens += ev.Usage.OutputTokens
		}
		if ev.Finish != "" {
			finish = ev.Finish
		}
		for _, d := range ev.ToolDeltas {
			cur := calls[d.Index]
			if cur == nil {
				cur = &provider.ToolDelta{Index: d.Index}
				calls[d.Index] = cur
			}
			if d.ID != "" {
				cur.ID = d.ID
			}
			cur.Name += d.Name
			cur.Arguments += d.Arguments
		}
	}
	return text.String(), calls, usage, finish
}

func TestChatStreamingText(t *testing.T) {
	var body map[string]any
	var key, ver string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key = r.Header.Get("x-api-key")
		ver = r.Header.Get("anthropic-version")
		json.NewDecoder(r.Body).Decode(&body)
		sse(w,
			`{"type":"message_start","message":{"usage":{"input_tokens":12}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
			`{"type":"message_stop"}`,
		)
	}))
	defer srv.Close()
	c, err := New(Options{BaseURL: srv.URL + "/v1", APIKey: "sk-ant-test-key-123456", Model: "claude-test", HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{
		{Role: conv.RoleSystem, Content: "be terse"},
		{Role: conv.RoleUser, Content: "hi"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	text, _, usage, finish := collect(t, s)
	if text != "hello world" || finish != "end_turn" {
		t.Fatalf("text=%q finish=%q", text, finish)
	}
	if usage.InputTokens != 12 || usage.OutputTokens != 5 {
		t.Fatalf("usage: %+v", usage)
	}
	if key != "sk-ant-test-key-123456" || ver != apiVersion {
		t.Fatalf("headers: key=%q version=%q", key, ver)
	}
	if body["stream"] != true || body["max_tokens"] != float64(8192) || body["system"] != "be terse" {
		t.Fatalf("payload: %+v", body)
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages: %+v", msgs)
	}
	if _, ok := body["tools"]; ok {
		t.Fatal("tools sent when none were requested")
	}
}

func TestToolUseAccumulation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"read_file"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":".go\"}"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		)
	}))
	defer srv.Close()
	c, _ := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m", HTTP: srv.Client()})
	s, err := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{{Role: conv.RoleUser, Content: "read"}},
		Tools: []provider.ToolDef{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}}})
	if err != nil {
		t.Fatal(err)
	}
	_, calls, _, finish := collect(t, s)
	if finish != "tool_use" || len(calls) != 1 {
		t.Fatalf("finish=%q calls=%+v", finish, calls)
	}
	call := calls[0]
	if call.ID != "toolu_1" || call.Name != "read_file" || call.Arguments != `{"path":"a.go"}` {
		t.Fatalf("call: %+v", call)
	}
}

func TestConversionOfToolExchange(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&body)
		sse(w, `{"type":"message_stop"}`)
	}))
	defer srv.Close()
	c, _ := New(Options{BaseURL: srv.URL, APIKey: "k", Model: "m", HTTP: srv.Client()})
	s, err := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{
		{Role: conv.RoleUser, Content: "run it"},
		{Role: conv.RoleAssistant, ToolCalls: []conv.ToolCall{{ID: "c1", Name: "run_bash", Arguments: `{"command":"ls"}`}}},
		{Role: conv.RoleTool, ToolCallID: "c1", Name: "run_bash", Content: "a.txt"},
		{Role: conv.RoleAssistant, Content: "done"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, s)
	msgs := body["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("messages: %+v", msgs)
	}
	assistant := msgs[1].(map[string]any)
	blocks := assistant["content"].([]any)
	if assistant["role"] != "assistant" || blocks[0].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("assistant blocks: %+v", blocks)
	}
	if blocks[0].(map[string]any)["input"].(map[string]any)["command"] != "ls" {
		t.Fatalf("tool input not decoded: %+v", blocks[0])
	}
	toolResult := msgs[2].(map[string]any)
	tr := toolResult["content"].([]any)[0].(map[string]any)
	if toolResult["role"] != "user" || tr["type"] != "tool_result" || tr["tool_use_id"] != "c1" {
		t.Fatalf("tool result: %+v", toolResult)
	}
}

func TestAPIErrorDoesNotLeakKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	}))
	defer srv.Close()
	key := "sk-ant-secret-value-123456"
	c, _ := New(Options{BaseURL: srv.URL, APIKey: key, Model: "m", HTTP: srv.Client(), MaxRetries: 1})
	_, err := c.Chat(context.Background(), provider.Request{Messages: []conv.Message{{Role: conv.RoleUser, Content: "x"}}})
	if err == nil {
		t.Fatal("expected an error")
	}
	var api *APIError
	if !apiAs(err, &api) || api.Status != 401 {
		t.Fatalf("err: %v", err)
	}
	if strings.Contains(err.Error(), key) {
		t.Fatal("API key leaked in the error")
	}
	if !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("no actionable hint: %v", err)
	}
}

func apiAs(err error, target **APIError) bool {
	e, ok := err.(*APIError)
	if ok {
		*target = e
	}
	return ok
}
