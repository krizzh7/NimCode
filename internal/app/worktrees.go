package app

import (
	"context"
	"path/filepath"

	"github.com/nimcode/nimcode/internal/worktrees"
)

// WorktreeManager builds a manager for the active workspace.
func (a *App) WorktreeManager() (*worktrees.Manager, error) {
	return worktrees.New(a.WS.Root, filepath.Join(a.Cfg.DataDir(), "worktrees"))
}

// ListWorktrees returns managed session worktrees.
func (a *App) ListWorktrees(ctx context.Context) ([]worktrees.Worktree, error) {
	m, err := a.WorktreeManager()
	if err != nil {
		return nil, err
	}
	return m.List(ctx)
}
