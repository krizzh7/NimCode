package resources

import (
	"strings"
	"testing"
)

func TestAggregation(t *testing.T) {
	tr := New(Budget{})
	if _, _, err := tr.Record("session-1", Usage{InputTokens: 10, OutputTokens: 5, Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tr.Record("session-1", Usage{InputTokens: 3, OutputTokens: 2, Model: "m", Errors: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tr.Record("session-2", Usage{InputTokens: 1}); err != nil {
		t.Fatal(err)
	}
	got := tr.Snapshot("session-1")
	if got.InputTokens != 13 || got.OutputTokens != 7 || got.Requests != 2 || got.Errors != 1 {
		t.Fatalf("snapshot: %+v", got)
	}
	if total := tr.Total(); total.InputTokens != 14 || total.Requests != 3 {
		t.Fatalf("total: %+v", total)
	}
	if scopes := tr.Scopes(); len(scopes) != 2 || scopes[0] != "session-1" {
		t.Fatalf("scopes: %v", scopes)
	}
	if empty := tr.Snapshot("missing"); empty.Requests != 0 {
		t.Fatalf("missing scope: %+v", empty)
	}
}

func TestBudgets(t *testing.T) {
	tr := New(Budget{MaxInputTokens: 100, MaxRequests: 2})
	if _, _, err := tr.Record("s", Usage{InputTokens: 60}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tr.Record("s", Usage{InputTokens: 30}); err != nil {
		t.Fatal(err)
	}
	_, _, err := tr.Record("s", Usage{InputTokens: 30})
	if err == nil || !strings.Contains(err.Error(), "input tokens") {
		t.Fatalf("token budget not enforced: %v", err)
	}
	// The overage is still recorded.
	if got := tr.Snapshot("s"); got.InputTokens != 120 {
		t.Fatalf("overage not recorded: %+v", got)
	}
	_, _, err = tr.Record("s", Usage{})
	if err == nil || !strings.Contains(err.Error(), "requests") {
		t.Fatalf("request budget not enforced: %v", err)
	}
	rem := tr.Remaining()
	if rem.MaxInputTokens != 0 || rem.MaxRequests != 0 || rem.MaxCostMicros != -1 {
		t.Fatalf("remaining: %+v", rem)
	}
}

func TestConcurrency(t *testing.T) {
	tr := New(Budget{MaxConcurrent: 2})
	if err := tr.TryAcquire(); err != nil {
		t.Fatal(err)
	}
	if err := tr.TryAcquire(); err != nil {
		t.Fatal(err)
	}
	if err := tr.TryAcquire(); err == nil {
		t.Fatal("concurrency cap not enforced")
	}
	if tr.Active() != 2 {
		t.Fatalf("active: %d", tr.Active())
	}
	tr.Release()
	if err := tr.TryAcquire(); err != nil {
		t.Fatalf("slot not released: %v", err)
	}
	tr.Release()
	tr.Release()
	if tr.Active() != 0 {
		t.Fatalf("active after releases: %d", tr.Active())
	}
}

func TestCostOnlyWhenPriced(t *testing.T) {
	tr := New(Budget{MaxCostMicros: 2500})
	if _, known, _ := tr.Record("s", Usage{Model: "unpriced", InputTokens: 1000}); known {
		t.Fatal("cost invented without pricing")
	}
	tr.SetPricing("priced", Pricing{InputPerMillion: 1_000_000, OutputPerMillion: 2_000_000})
	cost, known, err := tr.Record("s", Usage{Model: "priced", InputTokens: 1000, OutputTokens: 500})
	if !known || err != nil {
		t.Fatalf("cost: %d %v %v", cost, known, err)
	}
	if cost != 1000+1000 {
		t.Fatalf("cost math: %d", cost)
	}
	if _, _, err := tr.Record("s", Usage{Model: "priced", InputTokens: 1000}); err == nil || !strings.Contains(err.Error(), "cost") {
		t.Fatalf("cost budget not enforced: %v", err)
	}
}
