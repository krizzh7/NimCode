package agent

import (
	"context"
	"testing"

	"github.com/nimcode/nimcode/internal/provider"
)

func TestReasoningIsEmittedSeparately(t *testing.T) {
	p := newFake(
		[]provider.Event{{Reasoning: "considering the parser"}, text("done")},
	)
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	var reasoning string
	var kinds []EventKind
	if err := a.Run(context.Background(), "think", func(ev Event) {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == EventReasoning {
			reasoning += ev.Text
		}
	}); err != nil {
		t.Fatal(err)
	}
	if reasoning != "considering the parser" {
		t.Fatalf("reasoning: %q", reasoning)
	}
	// Reasoning must not be folded into the assistant content or history.
	if h := a.History(); len(h) != 2 || h[1].Content != "done" {
		t.Fatalf("history: %+v", h)
	}
	found := false
	for _, k := range kinds {
		if k == EventReasoning {
			found = true
		}
	}
	if !found {
		t.Fatalf("no reasoning event: %v", kinds)
	}
}
