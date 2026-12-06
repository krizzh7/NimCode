package app

import (
	"context"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
)

func TestPeerMessageInjectionAndCursor(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if _, err := a.CreateIntegrationGroup(ctx, "team"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.JoinIntegrationSession(ctx, "session-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendIntegrationMessage(ctx, "session-1", "direct", "please review the parser"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SwitchSession(ctx, "session-1"); err != nil {
		t.Fatal(err)
	}
	block := a.integrationContext(ctx)
	if !strings.Contains(block, "please review the parser") {
		t.Fatalf("peer message not injected: %q", block)
	}
	if !strings.Contains(block, "untrusted") {
		t.Fatalf("peer message not labeled untrusted: %q", block)
	}
	if again := a.integrationContext(ctx); again != "" {
		t.Fatalf("message injected twice: %q", again)
	}
	// A new message from a peer after the cursor is delivered. (A session's
	// own messages are never injected into its own context.)
	if _, err := a.SwitchSession(ctx, "session-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendIntegrationMessage(ctx, "", "broadcast", "new broadcast"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SwitchSession(ctx, "session-1"); err != nil {
		t.Fatal(err)
	}
	if next := a.integrationContext(ctx); !strings.Contains(next, "new broadcast") {
		t.Fatalf("new message missing: %q", next)
	}
}
