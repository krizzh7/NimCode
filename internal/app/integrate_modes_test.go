package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/permissions"
)

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func newTwoSessionApp(t *testing.T) (*App, context.Context, string) {
	t.Helper()
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	ctx := context.Background()
	if _, err := a.CreateIntegrationGroup(ctx, "team"); err != nil {
		t.Fatal(err)
	}
	source := a.Session.ID
	if _, err := a.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.JoinIntegrationSession(ctx, "session-2"); err != nil {
		t.Fatal(err)
	}
	return a, ctx, source
}

func TestIntegrateContextOnly(t *testing.T) {
	a, ctx, source := newTwoSessionApp(t)
	if err := a.Store.AppendMessage(ctx, source, conv.Message{Role: conv.RoleUser, Content: "source finding: parser bug"}); err != nil {
		t.Fatal(err)
	}
	summary, err := a.IntegrateSession(ctx, "session-1", "context")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "parser bug") || !strings.Contains(summary, "No files were changed") {
		t.Fatalf("summary: %s", summary)
	}
	inbox, err := a.InboxMessages(ctx, 10)
	if err != nil || len(inbox) == 0 {
		t.Fatalf("inbox: %v %v", inbox, err)
	}
	if !strings.Contains(inbox[len(inbox)-1].Content, "parser bug") {
		t.Fatalf("message not delivered: %+v", inbox)
	}
}

func TestIntegrateSharedReportsReservations(t *testing.T) {
	a, ctx, source := newTwoSessionApp(t)
	if _, err := a.Integration.Reserve(ctx, a.CurrentIntegrationGroupID(), source, "internal/x.go", time.Minute); err != nil {
		t.Fatal(err)
	}
	summary, err := a.IntegrateSession(ctx, "session-1", "shared")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Shared-workspace", "internal/x.go", "source holds"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary missing %q: %s", want, summary)
		}
	}
}

func TestIntegrateWorktreePlanApproveApply(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	repo := cfg.Workspace
	gitCmd(t, repo, "init", "-q")
	gitCmd(t, repo, "config", "user.email", "t@example.com")
	gitCmd(t, repo, "config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, repo, "add", "-A")
	gitCmd(t, repo, "commit", "-qm", "init")

	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if _, err := a.CreateIntegrationGroup(ctx, "team"); err != nil {
		t.Fatal(err)
	}
	source := a.Session.ID
	if _, err := a.NewSession(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.JoinIntegrationSession(ctx, "session-2"); err != nil {
		t.Fatal(err)
	}
	mgr, err := a.WorktreeManager()
	if err != nil {
		t.Fatal(err)
	}
	wt, err := mgr.Create(ctx, source, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	summary, err := a.IntegrateSession(ctx, "session-1", "worktree")
	if err != nil {
		t.Fatalf("%v\n%s", err, summary)
	}
	if !strings.Contains(summary, "Integration plan") {
		t.Fatalf("summary: %s", summary)
	}
	plans, err := a.Integration.Plans(ctx, a.CurrentIntegrationGroupID())
	if err != nil || len(plans) != 1 {
		t.Fatalf("plans: %v %v", plans, err)
	}
	plan := plans[0]
	if plan.Status != "READY_FOR_APPROVAL" || len(plan.Changes) != 1 || plan.Changes[0].Path != "a.txt" {
		t.Fatalf("plan: %+v", plan)
	}
	if _, err := a.ApplyIntegrationPlan(ctx, plan.ID); err == nil {
		t.Fatal("unapproved plan was applied")
	}
	if _, err := a.ApproveIntegrationPlan(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	applied, err := a.ApplyIntegrationPlan(ctx, plan.ID)
	if err != nil {
		t.Fatalf("%v (%+v)", err, applied)
	}
	if applied.Status != "COMPLETED" {
		t.Fatalf("status: %s (%v)", applied.Status, applied.History)
	}
	data, err := os.ReadFile(filepath.Join(repo, "a.txt"))
	if err != nil || string(data) != "two\n" {
		t.Fatalf("workspace not integrated: %q %v", data, err)
	}
}
