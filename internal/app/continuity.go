package app

import (
	"context"
	"fmt"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/continuity"
)

func (a *App) continuitySession() (id, alias string, ok bool) {
	if a.Session == nil {
		return "", "", false
	}
	return a.Session.ID, a.Session.Alias, true
}

// saveCheckpoint records durable state. Failures are surfaced as a notice,
// never silently swallowed, and never abort the task.
func (a *App) saveCheckpoint(ctx context.Context, objective, state, next, trust string, em func(agent.Event)) *continuity.Checkpoint {
	id, alias, ok := a.continuitySession()
	if !ok || a.Continuity == nil {
		return nil
	}
	if objective == "" {
		objective = "workspace task"
	}
	cp, err := a.Continuity.SaveCheckpoint(ctx, continuity.Checkpoint{
		SessionID: id, Alias: alias, Objective: objective, TaskState: state,
		NextAction: next, Trust: trust,
	})
	if err != nil {
		if em != nil {
			em(agent.Event{Kind: agent.EventNotice, Text: "continuity checkpoint failed: " + err.Error()})
		}
		return nil
	}
	mem, _ := a.Continuity.SessionMemory(ctx, id)
	if mem == nil {
		mem = &continuity.SessionMemory{SessionID: id}
	}
	mem.Objective = objective
	mem.CurrentTask = state
	mem.NextAction = next
	_ = a.Continuity.SetSessionMemory(ctx, *mem)
	return cp
}

// SaveManualCheckpoint records a user-confirmed checkpoint.
func (a *App) SaveManualCheckpoint(ctx context.Context) (*continuity.Checkpoint, error) {
	cp := a.saveCheckpoint(ctx, "manual checkpoint", "Paused", "resume from the last checkpoint", continuity.TrustUserConfirmed, nil)
	if cp == nil {
		return nil, fmt.Errorf("could not save a checkpoint (no active session or storage error)")
	}
	return cp, nil
}

// ContinuityHistory lists checkpoints for the active session.
func (a *App) ContinuityHistory(ctx context.Context, limit int) ([]continuity.Checkpoint, error) {
	if a.Continuity == nil {
		return nil, fmt.Errorf("continuity store is unavailable")
	}
	id, _, ok := a.continuitySession()
	if !ok {
		return nil, fmt.Errorf("no active session")
	}
	return a.Continuity.History(ctx, id, limit)
}

// RestoreContinuity returns the latest checkpoint and interruption state. It
// does not re-run anything.
func (a *App) RestoreContinuity(ctx context.Context) (*continuity.Checkpoint, bool, error) {
	if a.Continuity == nil {
		return nil, false, fmt.Errorf("continuity store is unavailable")
	}
	id, _, ok := a.continuitySession()
	if !ok {
		return nil, false, fmt.Errorf("no active session")
	}
	return a.Continuity.Restore(ctx, id)
}

// CurrentSessionMemory returns the working memory record, if any.
func (a *App) CurrentSessionMemory(ctx context.Context) (*continuity.SessionMemory, error) {
	if a.Continuity == nil {
		return nil, fmt.Errorf("continuity store is unavailable")
	}
	id, _, ok := a.continuitySession()
	if !ok {
		return nil, fmt.Errorf("no active session")
	}
	return a.Continuity.SessionMemory(ctx, id)
}
