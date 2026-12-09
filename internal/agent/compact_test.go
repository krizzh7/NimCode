package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
)

func TestAutoCompactHistory(t *testing.T) {
	p := newFake([]provider.Event{text("ok")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.HistoryBudget = 60
	var hist []conv.Message
	for i := 0; i < 20; i++ {
		hist = append(hist, conv.Message{Role: conv.RoleUser, Content: strings.Repeat("question ", 10)})
		hist = append(hist, conv.Message{Role: conv.RoleAssistant, Content: strings.Repeat("answer ", 10)})
	}
	// An assistant tool call directly followed by its result: compaction must
	// not leave the tool message orphaned.
	hist = append(hist,
		conv.Message{Role: conv.RoleAssistant, ToolCalls: []conv.ToolCall{{ID: "c1", Name: "read_file", Arguments: "{}"}}},
		conv.Message{Role: conv.RoleTool, ToolCallID: "c1", Content: "result"},
	)
	a.LoadHistory(hist)

	var events []Event
	if err := a.Run(context.Background(), "current question", func(ev Event) { events = append(events, ev) }); err != nil {
		t.Fatal(err)
	}
	h := a.History()
	if len(h) >= len(hist)+1 {
		t.Fatalf("history was not compacted: %d", len(h))
	}
	if h[0].Role != conv.RoleUser || !strings.Contains(h[0].Content, "compacted") {
		t.Fatalf("summary marker missing: %+v", h[0])
	}
	if len(h) > 1 && h[1].Role != conv.RoleUser {
		t.Fatalf("compaction did not start at a user turn: %s", h[1].Role)
	}
	for i, msg := range h {
		if msg.Role == conv.RoleTool {
			if i == 0 {
				t.Fatal("orphan tool message at the start")
			}
			prev := h[i-1]
			if prev.Role != conv.RoleAssistant || len(prev.ToolCalls) == 0 {
				t.Fatalf("tool message %d is orphaned after %s", i, prev.Role)
			}
		}
	}
	foundNotice := false
	for _, ev := range events {
		if ev.Kind == EventNotice && strings.Contains(ev.Text, "compacted") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatal("no compaction notice emitted")
	}
}

func TestNoAutoCompactUnderBudget(t *testing.T) {
	p := newFake([]provider.Event{text("ok")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.HistoryBudget = 0
	var hist []conv.Message
	for i := 0; i < 10; i++ {
		hist = append(hist, conv.Message{Role: conv.RoleUser, Content: strings.Repeat("q ", 100)})
	}
	a.LoadHistory(hist)
	if err := a.Run(context.Background(), "next", nil); err != nil {
		t.Fatal(err)
	}
	if got := len(a.History()); got != len(hist)+2 { // + user prompt + assistant reply
		t.Fatalf("history changed with compaction disabled: %d", got)
	}
}

func TestProjectMemoryInSystemPrompt(t *testing.T) {
	p := newFake([]provider.Event{text("ok")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.ProjectMemory = "Project memory: use tabs."
	if err := a.Run(context.Background(), "hi", nil); err != nil {
		t.Fatal(err)
	}
	msgs := p.requests()[0].Messages
	if msgs[0].Role != conv.RoleSystem || !strings.Contains(msgs[0].Content, "use tabs") {
		t.Fatalf("memory not in system prompt: %+v", msgs[0])
	}
}

func TestSystemPromptIncludesAppHelp(t *testing.T) {
	p := newFake([]provider.Event{text("ok")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	if err := a.Run(context.Background(), "how do I add a model?", nil); err != nil {
		t.Fatal(err)
	}
	system := p.requests()[0].Messages[0].Content
	for _, want := range []string{"/model", "Add model", "keyring", "never in config.yaml", "/integrate"} {
		if !strings.Contains(system, want) {
			t.Fatalf("system prompt missing %q", want)
		}
	}
}
