package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/sessions"
)

// Sessions lists recent sessions.
func (a *App) Sessions(ctx context.Context) ([]sessions.Session, error) {
	return a.Store.List(ctx, 30)
}

// NewSession creates a fresh session and makes it current.
func (a *App) NewSession(ctx context.Context) (*sessions.Session, error) {
	sess, err := a.Store.Create(ctx, sessions.Session{
		Workspace: a.WS.Root, Provider: a.Cfg.Provider, Model: a.Cfg.Model,
	})
	if err != nil {
		return nil, err
	}
	a.Agent.Reset()
	a.mu.Lock()
	a.saved = 0
	a.mu.Unlock()
	a.Session = sess
	return sess, nil
}

// SwitchSession loads a session by alias or ID and restores its history.
func (a *App) SwitchSession(ctx context.Context, idOrAlias string) ([]conv.Message, error) {
	sess, err := a.Store.Find(ctx, strings.TrimSpace(idOrAlias))
	if err != nil {
		return nil, err
	}
	msgs, err := a.Store.Messages(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	a.Agent.LoadHistory(msgs)
	a.mu.Lock()
	a.saved = len(msgs)
	a.mu.Unlock()
	a.Session = sess
	if strings.TrimSpace(sess.Model) != "" && a.Provider != nil {
		a.Provider.SetModel(sess.Model)
		a.Cfg.Model = sess.Model
	}
	return msgs, nil
}

// RenameSession changes an alias without changing the internal ID.
func (a *App) RenameSession(ctx context.Context, idOrAlias, newAlias string) error {
	if err := a.Store.Rename(ctx, idOrAlias, newAlias); err != nil {
		return err
	}
	if a.Session != nil {
		if refreshed, err := a.Store.Find(ctx, a.Session.ID); err == nil {
			a.Session = refreshed
		}
	}
	return nil
}

// CloseSession marks a session closed.
func (a *App) CloseSession(ctx context.Context, idOrAlias string) error {
	sess, err := a.Store.Find(ctx, idOrAlias)
	if err != nil {
		return err
	}
	if a.Session != nil && sess.ID == a.Session.ID {
		return fmt.Errorf("cannot close the active session; switch first")
	}
	return a.Store.SetStatus(ctx, sess.ID, "closed")
}

// CurrentSession describes the active session.
func (a *App) CurrentSession() string {
	if a.Session == nil {
		return "no active session"
	}
	return fmt.Sprintf("%s (%s) · %s · %s/%s", a.Session.Alias, a.Session.ID, a.Session.Status, a.Session.Provider, a.Session.Model)
}

// SetSessionStatus updates a session's lifecycle status and keeps the active
// in-memory session in sync.
func (a *App) SetSessionStatus(ctx context.Context, idOrAlias, status string) error {
	sess, err := a.Store.Find(ctx, idOrAlias)
	if err != nil {
		return err
	}
	if err := a.Store.SetStatus(ctx, sess.ID, status); err != nil {
		return err
	}
	if a.Session != nil && a.Session.ID == sess.ID {
		a.Session.Status = status
	}
	return nil
}
