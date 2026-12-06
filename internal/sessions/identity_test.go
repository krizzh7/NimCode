package sessions

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestAliasAssignmentAndNoReuse(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a, err := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if a.Alias != "session-1" || b.Alias != "session-2" {
		t.Fatalf("aliases: %q %q", a.Alias, b.Alias)
	}
	if err := s.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if c.Alias != "session-3" {
		t.Fatalf("alias was reused after deletion: %q", c.Alias)
	}
}

func TestRenameFindRoleStatus(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a, _ := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	b, _ := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if err := s.Rename(ctx, a.ID, "architect"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Find(ctx, "architect")
	if err != nil || got.ID != a.ID {
		t.Fatalf("find by alias: %+v %v", got, err)
	}
	if got, _ := s.Find(ctx, a.ID); got.Alias != "architect" {
		t.Fatalf("find by id: %+v", got)
	}
	if err := s.Rename(ctx, b.ID, "architect"); err == nil {
		t.Fatal("duplicate alias accepted")
	}
	if err := s.Rename(ctx, a.ID, "bad alias"); err == nil {
		t.Fatal("invalid alias accepted")
	}
	if err := s.SetRole(ctx, "architect", "planner"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, "architect", "Waiting"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Find(ctx, "architect")
	if got.Role != "planner" || got.Status != "Waiting" {
		t.Fatalf("role/status: %+v", got)
	}
	if _, err := s.Find(ctx, "missing"); err == nil {
		t.Fatal("missing session found")
	}
}

func TestLegacyDatabaseMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = db.Exec(`CREATE TABLE sessions (
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, provider TEXT NOT NULL, model TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active',
  input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE messages (id TEXT PRIMARY KEY, session_id TEXT, seq INTEGER, role TEXT, content TEXT, name TEXT, tool_call_id TEXT, tool_calls TEXT, created_at TEXT);
INSERT INTO sessions VALUES ('ses_old','/w','p','m','legacy title','active',0,0,'` + now + `','` + now + `');
INSERT INTO sessions VALUES ('ses_old2','/w','p','m','second','active',0,0,'` + now + `','` + now + `');`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	defer st.Close()
	list, err := st.List(context.Background(), 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
	aliases := map[string]bool{}
	for _, sess := range list {
		if sess.Alias == "" {
			t.Fatalf("legacy session not backfilled: %+v", sess)
		}
		if aliases[sess.Alias] {
			t.Fatalf("duplicate backfilled alias %q", sess.Alias)
		}
		aliases[sess.Alias] = true
	}
	if !aliases["session-1"] || !aliases["session-2"] {
		t.Fatalf("aliases: %v", aliases)
	}
}
