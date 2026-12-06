package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/collab"
	"github.com/nimcode/nimcode/internal/integration"
)

// CollabCoordinator returns the coordinator for the current integration group,
// creating it once per group.
func (a *App) CollabCoordinator(ctx context.Context) (*collab.Coordinator, error) {
	g, err := a.CurrentIntegrationGroup(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Collab == nil || a.collabGroup != g.ID {
		c, err := collab.New(ctx, a.Integration, g.ID, collab.Options{})
		if err != nil {
			return nil, err
		}
		a.Collab = c
		a.collabGroup = g.ID
	}
	return a.Collab, nil
}

// RegisterCollabAgent registers a session with a role.
func (a *App) RegisterCollabAgent(ctx context.Context, sessionRef, role string) error {
	c, err := a.CollabCoordinator(ctx)
	if err != nil {
		return err
	}
	sess, err := a.Store.Find(ctx, sessionRef)
	if err != nil {
		return err
	}
	return c.Register(collab.Agent{
		SessionID: sess.ID, Alias: sess.Alias, Role: collab.Role(strings.ToLower(role)),
		Model: sess.Model, Provider: sess.Provider,
	})
}

// CollabAgents lists registered agents.
func (a *App) CollabAgents(ctx context.Context) ([]collab.Agent, error) {
	c, err := a.CollabCoordinator(ctx)
	if err != nil {
		return nil, err
	}
	return c.Agents(), nil
}

// DelegateCollabTask assigns a task from the active session to another agent.
func (a *App) DelegateCollabTask(ctx context.Context, to, title string) (*integration.Task, error) {
	c, err := a.CollabCoordinator(ctx)
	if err != nil {
		return nil, err
	}
	if a.Session == nil {
		return nil, fmt.Errorf("no active session")
	}
	target, err := a.Store.Find(ctx, to)
	if err != nil {
		return nil, err
	}
	return c.Delegate(ctx, a.Session.ID, target.ID, title, "", "")
}

// CompleteCollabTask records a task report.
func (a *App) CompleteCollabTask(ctx context.Context, taskID, report string) error {
	c, err := a.CollabCoordinator(ctx)
	if err != nil {
		return err
	}
	return c.Complete(ctx, taskID, report)
}
