// Package collab coordinates agent roles, registration, and delegation on top
// of the integration engine. Messages are untrusted data: delegation creates a
// task and a message, never a permission grant.
package collab

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/nimcode/nimcode/internal/integration"
)

// Role is a configurable agent responsibility, not tied to a provider.
type Role string

const (
	RoleCoordinator Role = "coordinator"
	RoleArchitect   Role = "architect"
	RoleDeveloper   Role = "developer"
	RoleReviewer    Role = "reviewer"
	RoleTester      Role = "tester"
	RoleSecurity    Role = "security"
	RoleResearcher  Role = "researcher"
)

// Roles lists every supported role.
func Roles() []Role {
	return []Role{RoleCoordinator, RoleArchitect, RoleDeveloper, RoleReviewer, RoleTester, RoleSecurity, RoleResearcher}
}

// ValidRole reports whether r is supported.
func ValidRole(r Role) bool {
	for _, x := range Roles() {
		if x == r {
			return true
		}
	}
	return false
}

// Agent is a session registered as a collaborator.
type Agent struct {
	SessionID string
	Alias     string
	Role      Role
	Model     string
	Provider  string
	Status    string
}

// Agent statuses.
const (
	StatusAvailable = "available"
	StatusBusy      = "busy"
	StatusOffline   = "offline"
)

// Options bounds a coordinator.
type Options struct {
	MaxDepth  int // maximum delegation chain depth
	MaxAgents int // maximum registered agents
}

func (o Options) normalized() Options {
	if o.MaxDepth <= 0 {
		o.MaxDepth = 3
	}
	if o.MaxDepth > 10 {
		o.MaxDepth = 10
	}
	if o.MaxAgents <= 0 {
		o.MaxAgents = 6
	}
	if o.MaxAgents > 16 {
		o.MaxAgents = 16
	}
	return o
}

// Coordinator manages one integration group's agents.
type Coordinator struct {
	store   *integration.Store
	groupID string
	opts    Options
	mu      sync.Mutex
	agents  map[string]*Agent
}

// New validates the group and creates a coordinator.
func New(ctx context.Context, store *integration.Store, groupID string, opts Options) (*Coordinator, error) {
	if store == nil {
		return nil, fmt.Errorf("integration store is required")
	}
	g, err := store.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	return &Coordinator{store: store, groupID: g.ID, opts: opts.normalized(), agents: map[string]*Agent{}}, nil
}

// Register adds an agent. Roles are configurable; session IDs are unique.
func (c *Coordinator) Register(a Agent) error {
	a.SessionID = strings.TrimSpace(a.SessionID)
	if a.SessionID == "" {
		return fmt.Errorf("session id is empty")
	}
	if !ValidRole(a.Role) {
		return fmt.Errorf("invalid role %q", a.Role)
	}
	if a.Status == "" {
		a.Status = StatusAvailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.agents[a.SessionID]; ok {
		return fmt.Errorf("agent %q is already registered", a.SessionID)
	}
	if len(c.agents) >= c.opts.MaxAgents {
		return fmt.Errorf("maximum of %d agents reached", c.opts.MaxAgents)
	}
	cp := a
	c.agents[a.SessionID] = &cp
	return nil
}

// AssignRole changes an agent's role.
func (c *Coordinator) AssignRole(sessionID string, role Role) error {
	if !ValidRole(role) {
		return fmt.Errorf("invalid role %q", role)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.agents[sessionID]
	if !ok {
		return fmt.Errorf("agent %q is not registered", sessionID)
	}
	a.Role = role
	return nil
}

// SetStatus updates an agent's status.
func (c *Coordinator) SetStatus(sessionID, status string) error {
	switch status {
	case StatusAvailable, StatusBusy, StatusOffline:
	default:
		return fmt.Errorf("invalid agent status %q", status)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.agents[sessionID]
	if !ok {
		return fmt.Errorf("agent %q is not registered", sessionID)
	}
	a.Status = status
	return nil
}

// Agents lists registered agents sorted by session ID.
func (c *Coordinator) Agents() []Agent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Agent, 0, len(c.agents))
	for _, a := range c.agents {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

// Delegate creates a task for a registered recipient and records a
// task_request message. parentTaskID links the chain that bounds recursion.
func (c *Coordinator) Delegate(ctx context.Context, from, to, title, description, parentTaskID string) (*integration.Task, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("task title is empty")
	}
	c.mu.Lock()
	_, fromOK := c.agents[from]
	_, toOK := c.agents[to]
	c.mu.Unlock()
	if !fromOK {
		return nil, fmt.Errorf("sender %q is not a registered agent", from)
	}
	if !toOK {
		return nil, fmt.Errorf("recipient %q is not a registered agent", to)
	}
	depth, err := c.depth(ctx, parentTaskID)
	if err != nil {
		return nil, err
	}
	if depth >= c.opts.MaxDepth {
		return nil, fmt.Errorf("maximum delegation depth %d reached", c.opts.MaxDepth)
	}
	var deps []string
	if parentTaskID != "" {
		deps = []string{parentTaskID}
	}
	task, err := c.store.AddTask(ctx, c.groupID, title, description, to, deps, 0)
	if err != nil {
		return nil, err
	}
	if _, err := c.store.Send(ctx, c.groupID, from, to, "task_request", fmt.Sprintf("task %s: %s", task.ID, title)); err != nil {
		return task, fmt.Errorf("task created but message failed: %w", err)
	}
	return task, nil
}

// depth counts the delegation chain ending at taskID.
func (c *Coordinator) depth(ctx context.Context, taskID string) (int, error) {
	if taskID == "" {
		return 0, nil
	}
	tasks, err := c.store.Tasks(ctx, c.groupID)
	if err != nil {
		return 0, err
	}
	byID := make(map[string]integration.Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	d := 0
	cur := taskID
	seen := map[string]bool{}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		task, ok := byID[cur]
		if !ok {
			break
		}
		d++
		if len(task.DependsOn) == 0 {
			break
		}
		cur = task.DependsOn[0]
	}
	return d, nil
}

// Complete marks a task completed with its report.
func (c *Coordinator) Complete(ctx context.Context, taskID, report string) error {
	return c.store.SetTaskStatus(ctx, taskID, "Completed", report)
}

// Workload counts a session's pending and running tasks.
func (c *Coordinator) Workload(ctx context.Context, sessionID string) (int, error) {
	tasks, err := c.store.Tasks(ctx, c.groupID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, task := range tasks {
		if task.Assignee == sessionID && (task.Status == "Pending" || task.Status == "Running") {
			n++
		}
	}
	return n, nil
}
