package agent

import (
	"context"
	"testing"

	"github.com/nimcode/nimcode/internal/metrics"
	"github.com/nimcode/nimcode/internal/provider"
)

func TestContextMetricIsRecomputedRequestSize(t *testing.T) {
	p := newFake([]provider.Event{text("one")}, []provider.Event{text("two")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.Metrics = metrics.New()
	if err := a.Run(context.Background(), "first", nil); err != nil {
		t.Fatal(err)
	}
	reqs := p.requests()
	want := estimateMessages(reqs[0].Messages) + estimateTools(reqs[0].Tools)
	if got := a.Metrics.Snapshot().ContextTokens; got != want {
		t.Fatalf("context %d want %d", got, want)
	}
	if err := a.Run(context.Background(), "second", nil); err != nil {
		t.Fatal(err)
	}
	reqs = p.requests()
	want2 := estimateMessages(reqs[1].Messages) + estimateTools(reqs[1].Tools)
	got2 := a.Metrics.Snapshot().ContextTokens
	if got2 != want2 {
		t.Fatalf("second context %d want %d", got2, want2)
	}
	// Recomputed, not accumulated: growth is only the added turn.
	if got2 > want*2 {
		t.Fatalf("context looks cumulative: %d then %d", want, got2)
	}
}

func TestContextBreakdownSums(t *testing.T) {
	p := newFake([]provider.Event{text("hi")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.Metrics = metrics.New()
	if err := a.Run(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	sum := a.SystemTokens + a.ToolTokens + a.HistoryTokens + a.SnippetTokens
	if got := a.Metrics.Snapshot().ContextTokens; sum != got {
		t.Fatalf("breakdown %d != context %d", sum, got)
	}
	if a.SystemTokens == 0 || a.ToolTokens == 0 {
		t.Fatalf("system=%d tools=%d", a.SystemTokens, a.ToolTokens)
	}
	t.Logf("breakdown for a one-word prompt: system=%d tools=%d history=%d snippets=%d total=%d",
		a.SystemTokens, a.ToolTokens, a.HistoryTokens, a.SnippetTokens, sum)
}
