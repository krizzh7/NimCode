package sessions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/conv"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestCreateAppendResume(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	sess, err := s.Create(ctx, Session{Workspace: "/tmp/ws", Provider: "nvidia", Model: "m", Title: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if sess.ID == "" {
		t.Fatal("no id")
	}
	msgs := []conv.Message{
		{Role: conv.RoleUser, Content: "hello"},
		{Role: conv.RoleAssistant, Content: "hi", ToolCalls: []conv.ToolCall{{ID: "c1", Name: "read_file", Arguments: "{}"}}},
		{Role: conv.RoleTool, Name: "read_file", ToolCallID: "c1", Content: "contents"},
	}
	if err := s.AppendMessages(ctx, sess.ID, msgs); err != nil {
		t.Fatal(err)
	}
	got, loaded, err := s.Resume(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "first" || len(loaded) != 3 {
		t.Fatalf("session=%+v messages=%d", got, len(loaded))
	}
	if loaded[1].ToolCalls[0].Name != "read_file" || loaded[2].ToolCallID != "c1" {
		t.Fatalf("tool data lost: %+v", loaded)
	}
}

func TestListSearchDelete(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	a, _ := s.Create(ctx, Session{Workspace: "/w/a", Provider: "p", Model: "alpha", Title: "parser work"})
	b, _ := s.Create(ctx, Session{Workspace: "/w/b", Provider: "p", Model: "beta", Title: "other"})
	s.AppendMessage(ctx, b.ID, conv.Message{Role: conv.RoleUser, Content: "investigate the flux capacitor"})
	list, err := s.List(ctx, 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
	hits, err := s.Search(ctx, "flux", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != b.ID {
		t.Fatalf("search: %v %v", hits, err)
	}
	hits, _ = s.Search(ctx, "parser", 10)
	if len(hits) != 1 || hits[0].ID != a.ID {
		t.Fatalf("title search: %v", hits)
	}
	if err := s.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, a.ID); err == nil {
		t.Fatal("deleted session still loads")
	}
}

func TestUsage(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	sess, _ := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if err := s.AddUsage(ctx, sess.ID, 10, 5); err != nil {
		t.Fatal(err)
	}
	if err := s.AddUsage(ctx, sess.ID, 1, 2); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, sess.ID)
	if got.InputTokens != 11 || got.OutputTokens != 7 {
		t.Fatalf("usage: %+v", got)
	}
}

func TestExportRedactsSecrets(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	sess, _ := s.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	s.AppendMessage(ctx, sess.ID, conv.Message{Role: conv.RoleUser, Content: "use sk-abcdefghijklmnopqrstuvwxyz please"})
	md, err := s.ExportMarkdown(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(md, "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("secret leaked into markdown: %s", md)
	}
	raw, err := s.ExportJSON(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatal("secret leaked into json")
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("invalid export json: %v", err)
	}
}

func TestPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	sess, _ := s.Create(context.Background(), Session{Workspace: "/w", Provider: "p", Model: "m", Title: "persist"})
	s.AppendMessage(context.Background(), sess.ID, conv.Message{Role: conv.RoleUser, Content: "saved"})
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, msgs, err := s2.Resume(context.Background(), sess.ID)
	if err != nil || got.Title != "persist" || len(msgs) != 1 {
		t.Fatalf("reopen: %+v %d %v", got, len(msgs), err)
	}
}
