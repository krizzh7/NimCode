package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/continuity"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/portability"
	"github.com/nimcode/nimcode/internal/sessions"
)

// packForModel builds a portable context package for a target model.
func (a *App) packForModel(ctx context.Context, target string) portability.Package {
	history := a.Agent.History()
	objective := ""
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == conv.RoleUser {
			objective = history[i].Content
			break
		}
	}
	if objective == "" && a.Session != nil {
		objective = a.Session.Title
	}
	var cp *continuity.Checkpoint
	if c, _, err := a.RestoreContinuity(ctx); err == nil {
		cp = c
	}
	memText := ""
	if a.Memory != nil {
		memText, _ = a.Memory.ContextText(ctx, 2000)
	}
	snap := portability.Build(portability.SessionSnapshot{
		SessionID: sessionIDOf(a.Session), SourceModel: a.Provider.Model(),
		Objective: objective, Messages: history, Checkpoint: cp,
		ProjectMemory: memText,
	})
	return portability.Pack(snap, target, a.Cfg.ContextBudget, 0)
}

// SwitchModelWithContext switches models and reports what happens to the
// context. The full conversation stays persisted; nothing is silently lost.
func (a *App) SwitchModelWithContext(ctx context.Context, model string) (portability.Package, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return portability.Package{}, fmt.Errorf("model name is empty")
	}
	pkg := a.packForModel(ctx, model)
	if err := a.SwitchModel(model); err != nil {
		return pkg, err
	}
	a.Metrics.SetCapacity(a.ModelContextWindow(model))
	// Persist only after a validated switch; failures are reported, not fatal.
	if err := config.SetModel(a.Cfg.ConfigPath, model); err != nil {
		a.LastNotice = "model switched but config could not be saved: " + err.Error()
	}
	return pkg, nil
}

// ForkSession creates an independent session from the current context. The
// original session is untouched and remains resumable.
func (a *App) ForkSession(ctx context.Context) (*sessions.Session, []conv.Message, error) {
	if a.Session == nil {
		return nil, nil, fmt.Errorf("no active session")
	}
	a.persist(ctx)
	source := a.Session
	msgs := a.Agent.History()
	fork, err := a.Store.Create(ctx, sessions.Session{
		Workspace: source.Workspace, Provider: source.Provider, Model: source.Model,
		Title: "fork of " + source.Alias, Role: source.Role,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := a.Store.AppendMessages(ctx, fork.ID, msgs); err != nil {
		return nil, nil, err
	}
	a.Session = fork
	a.mu.Lock()
	a.saved = len(msgs)
	a.mu.Unlock()
	return fork, msgs, nil
}

func sessionIDOf(s *sessions.Session) string {
	if s == nil {
		return ""
	}
	return s.ID
}
