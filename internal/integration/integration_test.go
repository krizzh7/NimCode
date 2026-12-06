package integration

import (
	"context"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestGroupAndMembership(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	g, err := s.CreateGroup(ctx, "alpha", "/ws")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGroup(ctx, "alpha", "/ws"); err == nil {
		t.Fatal("duplicate group accepted")
	}
	if err := s.Join(ctx, "alpha", "ses_1", "session-1", "architect"); err != nil {
		t.Fatal(err)
	}
	if err := s.Join(ctx, g.ID, "ses_2", "session-2", "developer"); err != nil {
		t.Fatal(err)
	}
	if err := s.Join(ctx, "missing", "ses_3", "session-3", ""); err == nil {
		t.Fatal("joined a missing group")
	}
	members, err := s.Members(ctx, "alpha")
	if err != nil || len(members) != 2 {
		t.Fatalf("members: %v %v", members, err)
	}
	if err := s.Leave(ctx, "alpha", "ses_2"); err != nil {
		t.Fatal(err)
	}
	if err := s.Leave(ctx, "alpha", "ses_2"); err == nil {
		t.Fatal("double leave accepted")
	}
	if err := s.SetGroupStatus(ctx, "alpha", "bogus"); err == nil {
		t.Fatal("invalid status accepted")
	}
	if err := s.SetGroupStatus(ctx, "alpha", StatusPaused); err != nil {
		t.Fatal(err)
	}
}

func TestMessagesRouting(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateGroup(ctx, "team", "/ws"); err != nil {
		t.Fatal(err)
	}
	s.Join(ctx, "team", "ses_1", "session-1", "")
	s.Join(ctx, "team", "ses_2", "session-2", "")
	if _, err := s.Send(ctx, "team", "ses_1", "ses_2", "", "please implement X"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, "team", "ses_1", "", "", "broadcast update"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, "team", "ses_9", "ses_2", "", "from outsider"); err == nil {
		t.Fatal("non-member sender accepted")
	}
	if _, err := s.Send(ctx, "team", "ses_1", "ses_9", "", "to outsider"); err == nil {
		t.Fatal("non-member recipient accepted")
	}
	if _, err := s.Send(ctx, "team", "ses_1", "ses_2", "", "  "); err == nil {
		t.Fatal("empty message accepted")
	}
	msgs, err := s.Messages(ctx, "team", 10)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("messages: %v %v", msgs, err)
	}
	if msgs[0].Kind != "direct" || msgs[1].Kind != "broadcast" || msgs[1].To != "" {
		t.Fatalf("kind/default routing: %+v", msgs)
	}
	s.SetGroupStatus(ctx, "team", StatusClosed)
	if _, err := s.Send(ctx, "team", "ses_1", "ses_2", "", "after close"); err == nil {
		t.Fatal("message accepted in a closed group")
	}
}

func TestTaskDependencies(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	s.CreateGroup(ctx, "work", "/ws")
	a, err := s.AddTask(ctx, "work", "design", "", "session-1", nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddTask(ctx, "work", "implement", "", "session-2", []string{a.ID}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTask(ctx, "work", "bad dep", "", "", []string{"tsk_missing"}, 0); err == nil {
		t.Fatal("missing dependency accepted")
	}
	next, err := s.NextTask(ctx, "work")
	if err != nil || next == nil || next.ID != a.ID {
		t.Fatalf("next should be the dependency: %+v %v", next, err)
	}
	if err := s.SetTaskStatus(ctx, a.ID, "Completed", "done"); err != nil {
		t.Fatal(err)
	}
	next, _ = s.NextTask(ctx, "work")
	if next == nil || next.ID != b.ID {
		t.Fatalf("dependent task not released: %+v", next)
	}
	if err := s.SetTaskStatus(ctx, b.ID, "Bogus", ""); err == nil {
		t.Fatal("invalid task status accepted")
	}
	if err := s.SetTaskStatus(ctx, "tsk_missing", "Completed", ""); err == nil {
		t.Fatal("missing task updated")
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "i.db")
	s, _ := Open(path)
	ctx := context.Background()
	s.CreateGroup(ctx, "persist", "/ws")
	s.Join(ctx, "persist", "ses_1", "session-1", "")
	s.Send(ctx, "persist", "ses_1", "", "", "hello")
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	msgs, err := s2.Messages(ctx, "persist", 10)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "hello" {
		t.Fatalf("messages: %v %v", msgs, err)
	}
	members, _ := s2.Members(ctx, "persist")
	if len(members) != 1 || members[0].Alias != "session-1" {
		t.Fatalf("members: %v", members)
	}
}
