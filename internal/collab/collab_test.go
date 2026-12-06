package collab

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/integration"
)

func setup(t *testing.T, opts Options) (*Coordinator, *integration.Store) {
	t.Helper()
	ctx := context.Background()
	store, err := integration.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.CreateGroup(ctx, "team", "/ws"); err != nil {
		t.Fatal(err)
	}
	store.Join(ctx, "team", "ses_1", "session-1", "")
	store.Join(ctx, "team", "ses_2", "session-2", "")
	c, err := New(ctx, store, "team", opts)
	if err != nil {
		t.Fatal(err)
	}
	return c, store
}

func TestRegistrationLimitsAndRoles(t *testing.T) {
	c, _ := setup(t, Options{MaxAgents: 2})
	if err := c.Register(Agent{SessionID: "ses_1", Role: RoleArchitect}); err != nil {
		t.Fatal(err)
	}
	if err := c.Register(Agent{SessionID: "ses_1", Role: RoleDeveloper}); err == nil {
		t.Fatal("duplicate agent accepted")
	}
	if err := c.Register(Agent{SessionID: "ses_2", Role: "wizard"}); err == nil {
		t.Fatal("invalid role accepted")
	}
	if err := c.Register(Agent{SessionID: "ses_2", Role: RoleDeveloper}); err != nil {
		t.Fatal(err)
	}
	if err := c.Register(Agent{SessionID: "ses_3", Role: RoleReviewer}); err == nil {
		t.Fatal("agent cap not enforced")
	}
	if err := c.AssignRole("ses_1", RoleCoordinator); err != nil {
		t.Fatal(err)
	}
	if err := c.SetStatus("ses_1", "bogus"); err == nil {
		t.Fatal("invalid status accepted")
	}
	if err := c.SetStatus("ses_1", StatusBusy); err != nil {
		t.Fatal(err)
	}
	agents := c.Agents()
	if len(agents) != 2 || agents[0].Role != RoleCoordinator || agents[0].Status != StatusBusy {
		t.Fatalf("agents: %+v", agents)
	}
}

func TestDelegationCreatesTaskAndMessage(t *testing.T) {
	c, store := setup(t, Options{})
	c.Register(Agent{SessionID: "ses_1", Role: RoleCoordinator})
	c.Register(Agent{SessionID: "ses_2", Role: RoleDeveloper})
	ctx := context.Background()
	task, err := c.Delegate(ctx, "ses_1", "ses_2", "implement parser", "details", "")
	if err != nil {
		t.Fatal(err)
	}
	if task.Assignee != "ses_2" || task.Status != "Pending" {
		t.Fatalf("task: %+v", task)
	}
	msgs, err := store.Messages(ctx, "team", 10)
	if err != nil || len(msgs) != 1 || msgs[0].Kind != "task_request" || !strings.Contains(msgs[0].Content, task.ID) {
		t.Fatalf("messages: %+v %v", msgs, err)
	}
	if _, err := c.Delegate(ctx, "ses_9", "ses_2", "x", "", ""); err == nil {
		t.Fatal("unregistered sender accepted")
	}
	if _, err := c.Delegate(ctx, "ses_1", "ses_9", "x", "", ""); err == nil {
		t.Fatal("unregistered recipient accepted")
	}
	if _, err := c.Delegate(ctx, "ses_1", "ses_2", "  ", "", ""); err == nil {
		t.Fatal("empty title accepted")
	}
}

func TestDelegationDepthLimit(t *testing.T) {
	c, _ := setup(t, Options{MaxDepth: 2})
	c.Register(Agent{SessionID: "ses_1", Role: RoleCoordinator})
	c.Register(Agent{SessionID: "ses_2", Role: RoleDeveloper})
	ctx := context.Background()
	root, err := c.Delegate(ctx, "ses_1", "ses_2", "root", "", "")
	if err != nil {
		t.Fatal(err)
	}
	child, err := c.Delegate(ctx, "ses_2", "ses_1", "child", "", root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Delegate(ctx, "ses_1", "ses_2", "grandchild", "", child.ID); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("depth limit not enforced: %v", err)
	}
}

func TestWorkloadAndCompletion(t *testing.T) {
	c, _ := setup(t, Options{})
	c.Register(Agent{SessionID: "ses_1", Role: RoleCoordinator})
	c.Register(Agent{SessionID: "ses_2", Role: RoleDeveloper})
	ctx := context.Background()
	task, err := c.Delegate(ctx, "ses_1", "ses_2", "work", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := c.Workload(ctx, "ses_2"); err != nil || n != 1 {
		t.Fatalf("workload: %d %v", n, err)
	}
	if err := c.Complete(ctx, task.ID, "implemented and tested"); err != nil {
		t.Fatal(err)
	}
	if n, _ := c.Workload(ctx, "ses_2"); n != 0 {
		t.Fatalf("workload after completion: %d", n)
	}
	tasks, _ := c.store.Tasks(ctx, "team")
	if tasks[0].Report != "implemented and tested" {
		t.Fatalf("report not stored: %+v", tasks[0])
	}
}
