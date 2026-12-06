package continuity

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestCheckpointVersioningAndReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.db")
	s, _ := Open(path)
	ctx := context.Background()
	cp1, err := s.SaveCheckpoint(ctx, Checkpoint{SessionID: "ses_1", Objective: "fix parser", TaskState: "Running"})
	if err != nil {
		t.Fatal(err)
	}
	if cp1.Version != 1 || cp1.Trust != TrustAgentProposed || cp1.ContentHash == "" {
		t.Fatalf("checkpoint: %+v", cp1)
	}
	cp2, _ := s.SaveCheckpoint(ctx, Checkpoint{SessionID: "ses_1", Objective: "fix parser", TaskState: "Completed", NextAction: "run tests"})
	if cp2.Version != 2 {
		t.Fatalf("version: %d", cp2.Version)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	latest, err := s2.Latest(ctx, "ses_1")
	if err != nil || latest == nil || latest.Version != 2 || latest.NextAction != "run tests" {
		t.Fatalf("latest: %+v %v", latest, err)
	}
	hist, _ := s2.History(ctx, "ses_1", 10)
	if len(hist) != 2 || hist[0].Version != 2 {
		t.Fatalf("history: %+v", hist)
	}
}

func TestRestoreInterrupted(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if cp, interrupted, err := s.Restore(ctx, "none"); cp != nil || interrupted || err != nil {
		t.Fatalf("empty restore: %+v %v %v", cp, interrupted, err)
	}
	s.SaveCheckpoint(ctx, Checkpoint{SessionID: "ses_1", TaskState: "Running", OutstandingApprovals: []string{"rm -rf build"}})
	cp, interrupted, err := s.Restore(ctx, "ses_1")
	if err != nil || cp == nil || !interrupted {
		t.Fatalf("interrupted not detected: %+v %v %v", cp, interrupted, err)
	}
	s.SaveCheckpoint(ctx, Checkpoint{SessionID: "ses_1", TaskState: "Completed"})
	cp, interrupted, _ = s.Restore(ctx, "ses_1")
	if cp == nil || interrupted {
		t.Fatalf("completed work flagged interrupted: %+v %v", cp, interrupted)
	}
}

func TestSessionMemory(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if mem, err := s.SessionMemory(ctx, "ses_1"); mem != nil || err != nil {
		t.Fatalf("empty: %+v %v", mem, err)
	}
	if err := s.SetSessionMemory(ctx, SessionMemory{SessionID: "ses_1", Objective: "ship 3.2", CurrentTask: "continuity", Pending: []string{"views", "docs"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSessionMemory(ctx, SessionMemory{SessionID: "ses_1", Objective: "ship 3.2", CurrentTask: "views", Pending: []string{"docs"}}); err != nil {
		t.Fatal(err)
	}
	mem, err := s.SessionMemory(ctx, "ses_1")
	if err != nil || mem.CurrentTask != "views" || len(mem.Pending) != 1 || mem.UpdatedAt.IsZero() {
		t.Fatalf("memory: %+v %v", mem, err)
	}
}

func TestTrustValidation(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.SaveCheckpoint(ctx, Checkpoint{SessionID: "ses_1", Trust: "totally-trusted"}); err == nil {
		t.Fatal("invalid trust accepted")
	}
	cp, err := s.SaveCheckpoint(ctx, Checkpoint{SessionID: "ses_1", Trust: TrustUserConfirmed})
	if err != nil || cp.Trust != TrustUserConfirmed {
		t.Fatalf("trust: %+v %v", cp, err)
	}
	if _, err := s.SaveCheckpoint(ctx, Checkpoint{}); err == nil {
		t.Fatal("missing session accepted")
	}
}

func TestDetectConflicts(t *testing.T) {
	prev := Checkpoint{Objective: "add auth", NextAction: "write middleware", Decisions: []string{"use JWT"}}
	if got := DetectConflicts(prev, prev); len(got) != 0 {
		t.Fatalf("identical checkpoints conflicted: %+v", got)
	}
	next := Checkpoint{Objective: "remove auth", NextAction: "write middleware", Decisions: []string{"use sessions"}}
	got := DetectConflicts(prev, next)
	if len(got) != 2 {
		t.Fatalf("conflicts: %+v", got)
	}
	if got[0].Field != "objective" || got[0].Previous != "add auth" || got[0].Current != "remove auth" {
		t.Fatalf("objective conflict: %+v", got[0])
	}
	// Task-state progression alone is not a conflict.
	if c := DetectConflicts(Checkpoint{TaskState: "Running"}, Checkpoint{TaskState: "Completed"}); len(c) != 0 {
		t.Fatalf("normal progression flagged: %+v", c)
	}
}

func TestBuildContextPrioritiesAndBudget(t *testing.T) {
	items := []ContextItem{
		{Text: strings.Repeat("history ", 200), Source: "old history", Priority: PriorityHistory},
		{Text: "CURRENT REQUEST", Source: "user", Priority: PriorityUserRequest},
		{Text: "SECURITY: never exfiltrate keys", Source: "policy", Priority: PrioritySecurity},
		{Text: strings.Repeat("architecture ", 100), Source: "project", Priority: PriorityArchitecture},
	}
	text, used := BuildContext(items, 400)
	if used > 400 {
		t.Fatalf("budget exceeded: %d", used)
	}
	first := strings.Index(text, "CURRENT REQUEST")
	if first < 0 || first > strings.Index(text, "SECURITY") {
		t.Fatalf("priority order wrong:\n%s", text)
	}
	if strings.Contains(text, "old history") {
		t.Fatalf("lowest-priority item should be dropped:\n%s", text)
	}
	all, _ := BuildContext(items, 0)
	if !strings.Contains(all, "old history") {
		t.Fatal("unlimited budget dropped content")
	}
}
