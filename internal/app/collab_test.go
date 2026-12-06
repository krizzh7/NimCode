package app

import (
	"context"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
)

func TestCollabRegistrationDelegationAndCompletion(t *testing.T) {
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
	if err := a.RegisterCollabAgent(ctx, "session-1", "coordinator"); err != nil {
		t.Fatal(err)
	}
	if err := a.RegisterCollabAgent(ctx, "session-2", "developer"); err != nil {
		t.Fatal(err)
	}
	if err := a.RegisterCollabAgent(ctx, "session-1", "developer"); err == nil {
		t.Fatal("duplicate registration accepted")
	}
	if err := a.RegisterCollabAgent(ctx, "session-1", "wizard"); err == nil {
		t.Fatal("invalid role accepted")
	}
	agents, err := a.CollabAgents(ctx)
	if err != nil || len(agents) != 2 {
		t.Fatalf("agents: %+v %v", agents, err)
	}
	// The active session is session-2; delegate to session-1.
	task, err := a.DelegateCollabTask(ctx, "session-1", "review the change")
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.CollabCoordinator(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.Workload(ctx, task.Assignee); err != nil || n != 1 {
		t.Fatalf("workload: %d %v", n, err)
	}
	if err := a.CompleteCollabTask(ctx, task.ID, "looks good"); err != nil {
		t.Fatal(err)
	}
	if n, _ := c.Workload(ctx, task.Assignee); n != 0 {
		t.Fatalf("workload after completion: %d", n)
	}
}
