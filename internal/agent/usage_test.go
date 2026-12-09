package agent

import (
	"context"
	"testing"

	"github.com/nimcode/nimcode/internal/provider"
)

func TestUsageCountedOnce(t *testing.T) {
	p := newFake([]provider.Event{
		{Usage: &provider.Usage{InputTokens: 10, OutputTokens: 2}},
		{Usage: &provider.Usage{InputTokens: 20, OutputTokens: 5}},
		text("done"),
	})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	var usages []*provider.Usage
	if err := a.Run(context.Background(), "x", func(ev Event) {
		if ev.Kind == EventUsage {
			usages = append(usages, ev.Usage)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(usages) != 1 {
		t.Fatalf("usage emitted %d times", len(usages))
	}
	if usages[0].InputTokens != 20 || usages[0].OutputTokens != 5 {
		t.Fatalf("not the final usage object: %+v", usages[0])
	}
}
