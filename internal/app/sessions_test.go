package app

import (
	"context"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
)

func TestSessionSwitchPreservesHistory(t *testing.T) {
	srv := mockServer(t, `{"choices":[{"delta":{"content":"first answer"},"finish_reason":"stop"}]}`, `{"choices":[{"delta":{"content":"second answer"},"finish_reason":"stop"}]}`)
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if err := a.Send(ctx, "first question", nil); err != nil {
		t.Fatal(err)
	}
	first := a.Session
	if first.Alias != "session-1" {
		t.Fatalf("first alias: %q", first.Alias)
	}
	if _, err := a.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	if a.Session.Alias != "session-2" {
		t.Fatalf("second alias: %q", a.Session.Alias)
	}
	if len(a.Agent.History()) != 0 {
		t.Fatal("new session inherited history")
	}
	msgs, err := a.SwitchSession(ctx, "session-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || len(a.Agent.History()) != 2 {
		t.Fatalf("history not restored: %d %d", len(msgs), len(a.Agent.History()))
	}
	if a.Session.ID != first.ID {
		t.Fatal("session identity not restored")
	}
	if err := a.RenameSession(ctx, "session-1", "architect"); err != nil {
		t.Fatal(err)
	}
	if a.Session.Alias != "architect" {
		t.Fatalf("rename not reflected: %q", a.Session.Alias)
	}
	if err := a.CloseSession(ctx, "session-2"); err != nil {
		t.Fatal(err)
	}
	if err := a.CloseSession(ctx, "architect"); err == nil {
		t.Fatal("active session was closable")
	}
}

func TestSwitchSessionFallsBackFromUnavailableModel(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	before := a.Cfg.Model
	sess := a.Session
	sess.Model = "ghost-model"
	if err := a.Store.Update(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SwitchSession(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if a.Cfg.Model != before {
		t.Fatalf("invalid saved model was applied: %q", a.Cfg.Model)
	}
	if !strings.Contains(a.LastNotice, "unavailable") {
		t.Fatalf("no visible notice: %q", a.LastNotice)
	}
}
