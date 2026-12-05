package memory

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAddListSearchDelete(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	e, err := s.Add(ctx, Entry{Kind: KindConvention, Content: "Use tabs in Go files", Provenance: "user", Confidence: 0.9})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID == "" || e.Status != StatusProposed {
		t.Fatalf("entry: %+v", e)
	}
	if _, err := s.Add(ctx, Entry{Kind: "bogus", Content: "x"}); err == nil {
		t.Fatal("invalid kind accepted")
	}
	if _, err := s.Add(ctx, Entry{Kind: KindIssue, Content: "  "}); err == nil {
		t.Fatal("empty content accepted")
	}
	list, err := s.List(ctx, Filter{Kind: KindConvention})
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	hits, err := s.Search(ctx, "tabs", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("search: %v %v", hits, err)
	}
	if err := s.Delete(ctx, e.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, e.ID); err == nil {
		t.Fatal("double delete should fail")
	}
}

func TestTrustGate(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	proposal, err := s.ProposeFromModel(ctx, KindDecision, "The codebase uses an event bus", "agent", "session:ses_1", 0.99)
	if err != nil {
		t.Fatal(err)
	}
	if proposal.Confidence > 0.5 {
		t.Fatalf("model confidence was not capped: %f", proposal.Confidence)
	}
	if proposal.Status != StatusProposed {
		t.Fatalf("model memory is not proposed: %s", proposal.Status)
	}
	text, err := s.ContextText(ctx, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if text != "" {
		t.Fatalf("unconfirmed memory leaked into context: %q", text)
	}
	if err := s.Confirm(ctx, proposal.ID); err != nil {
		t.Fatal(err)
	}
	text, _ = s.ContextText(ctx, 2000)
	if !strings.Contains(text, "event bus") {
		t.Fatalf("confirmed memory missing: %q", text)
	}
}

func TestRejectAndCorrect(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a, _ := s.Add(ctx, Entry{Kind: KindIssue, Content: "flaky test in parser", Confidence: 0.4})
	if err := s.Reject(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if text, _ := s.ContextText(ctx, 2000); strings.Contains(text, "flaky") {
		t.Fatal("rejected memory in context")
	}
	if err := s.Correct(ctx, a.ID, "parser test is not flaky; it had a fixed sleep", 0.95); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx, Filter{Status: StatusConfirmed})
	if len(list) != 1 || !strings.Contains(list[0].Content, "not flaky") {
		t.Fatalf("correction failed: %+v", list)
	}
	if err := s.Correct(ctx, "missing", "x", 0.5); err == nil {
		t.Fatal("correcting a missing id should fail")
	}
}

func TestContextBoundedAndPrioritized(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		e, _ := s.Add(ctx, Entry{Kind: KindInstruction, Content: strings.Repeat("detailed instruction ", 10), Confidence: 0.9})
		s.Confirm(ctx, e.ID)
	}
	text, err := s.ContextText(ctx, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > 300 {
		t.Fatalf("context not bounded: %d", len(text))
	}
	confirmed, proposed, err := s.Counts(ctx)
	if err != nil || confirmed != 10 || proposed != 0 {
		t.Fatalf("counts: %d %d %v", confirmed, proposed, err)
	}
}

func TestProvenancePersisted(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	e, _ := s.Add(ctx, Entry{Kind: KindDependency, Content: "sqlite is modernc.org/sqlite", Provenance: "file:go.mod", Source: "index", Tags: []string{"db", "go"}})
	list, _ := s.List(ctx, Filter{})
	if len(list) != 1 || list[0].Provenance != "file:go.mod" || len(list[0].Tags) != 2 {
		t.Fatalf("provenance lost: %+v", list)
	}
	if list[0].CreatedAt.IsZero() || list[0].UpdatedAt.IsZero() {
		t.Fatal("timestamps missing")
	}
	_ = e
}
