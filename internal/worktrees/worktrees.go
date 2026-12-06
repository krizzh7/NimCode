// Package worktrees manages isolated Git worktrees for agent sessions.
//
// Destructive operations require explicit intent: removal refuses dirty
// worktrees unless the caller passes force, and branches are never deleted.
package worktrees

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Worktree is an isolated session checkout.
type Worktree struct {
	SessionID string
	Path      string
	Branch    string
	Base      string
	CreatedAt time.Time
}

// Manager creates and inspects worktrees for one repository.
type Manager struct {
	Repo string
	Root string
	mu   sync.Mutex
}

// New validates the repository and prepares the worktree root.
func New(repo, root string) (*Manager, error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	// Git reports canonical paths, so both the repository and the managed root
	// must be canonical too. Otherwise a symlinked parent (for example
	// /var -> /private/var on macOS) makes every worktree invisible.
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(abs, ".git")); err != nil {
		return nil, fmt.Errorf("%s is not a Git repository: %w", abs, err)
	}
	if root == "" {
		root = filepath.Join(abs, ".nimcode", "worktrees")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return nil, err
	}
	return &Manager{Repo: abs, Root: rootReal}, nil
}

// contains reports whether p is inside the managed root using path-aware
// comparison rather than a string prefix.
func (m *Manager) contains(p string) bool {
	rel, err := filepath.Rel(m.Root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validSession(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("session id is empty")
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return fmt.Errorf("invalid session id %q", id)
		}
	}
	return nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// withLock serializes Git mutations within and across processes. A stale lock
// is never removed automatically; the caller must inspect it.
func (m *Manager) withLock(fn func() error) error {
	lock := filepath.Join(m.Root, ".lock")
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("worktree lock is held (%s); another operation may be running", lock)
	}
	defer os.Remove(lock)
	_ = f.Close()
	return fn()
}

// Create makes a worktree and branch for a session.
func (m *Manager) Create(ctx context.Context, sessionID, base string) (*Worktree, error) {
	if err := validSession(sessionID); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var wt *Worktree
	err := m.withLock(func() error {
		path := filepath.Join(m.Root, sessionID)
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("a worktree for %q already exists at %s", sessionID, path)
		}
		if strings.TrimSpace(base) == "" {
			base = "HEAD"
		}
		branch := "nimcode/" + sessionID
		var err error
		if _, berr := runGit(ctx, m.Repo, "rev-parse", "--verify", branch); berr == nil {
			_, err = runGit(ctx, m.Repo, "worktree", "add", path, branch)
		} else {
			_, err = runGit(ctx, m.Repo, "worktree", "add", "-b", branch, path, base)
		}
		if err != nil {
			return err
		}
		canonical := path
		if real, rerr := filepath.EvalSymlinks(path); rerr == nil {
			canonical = real
		}
		wt = &Worktree{SessionID: sessionID, Path: canonical, Branch: branch, Base: base, CreatedAt: time.Now().UTC()}
		return nil
	})
	return wt, err
}

// List returns worktrees managed under the root.
func (m *Manager) List(ctx context.Context) ([]Worktree, error) {
	out, err := runGit(ctx, m.Repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var list []Worktree
	var cur Worktree
	flush := func() {
		if cur.Path != "" {
			// Normalize what Git reported before comparing.
			if real, err := filepath.EvalSymlinks(cur.Path); err == nil {
				cur.Path = real
			}
			if m.contains(cur.Path) {
				cur.SessionID = filepath.Base(cur.Path)
				list = append(list, cur)
			}
		}
		cur = Worktree{}
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "branch refs/heads/"):
			cur.Branch = strings.TrimPrefix(line, "branch refs/heads/")
		}
	}
	flush()
	sort.Slice(list, func(i, j int) bool { return list[i].SessionID < list[j].SessionID })
	return list, nil
}

// Get finds a session's worktree.
func (m *Manager) Get(ctx context.Context, sessionID string) (*Worktree, error) {
	list, err := m.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].SessionID == sessionID {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("no worktree for session %q", sessionID)
}

// Status reports uncommitted changes in a worktree.
func (m *Manager) Status(ctx context.Context, sessionID string) (bool, []string, error) {
	wt, err := m.Get(ctx, sessionID)
	if err != nil {
		return false, nil, err
	}
	out, err := runGit(ctx, wt.Path, "status", "--porcelain")
	if err != nil {
		return false, nil, err
	}
	var files []string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			files = append(files, line)
		}
	}
	return len(files) > 0, files, nil
}

// Commits returns the worktree's recent commits.
func (m *Manager) Commits(ctx context.Context, sessionID string, limit int) (string, error) {
	wt, err := m.Get(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if limit <= 0 || limit > 50 {
		limit = 5
	}
	out, err := runGit(ctx, wt.Path, "log", "--oneline", "-n", fmt.Sprintf("%d", limit))
	return strings.TrimSpace(out), err
}

// Remove deletes a worktree. Dirty worktrees require force; branches are kept.
func (m *Manager) Remove(ctx context.Context, sessionID string, force bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dirty, files, err := m.Status(ctx, sessionID)
	if err != nil {
		return err
	}
	if dirty && !force {
		return fmt.Errorf("worktree %q has %d uncommitted change(s); commit them or pass explicit force approval", sessionID, len(files))
	}
	wt, err := m.Get(ctx, sessionID)
	if err != nil {
		return err
	}
	return m.withLock(func() error {
		args := []string{"worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		_, err := runGit(ctx, m.Repo, append(args, wt.Path)...)
		return err
	})
}

// Prune cleans Git's administrative records for missing worktrees. It never
// deletes files.
func (m *Manager) Prune(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.withLock(func() error {
		_, err := runGit(ctx, m.Repo, "worktree", "prune")
		return err
	})
}

// Stale lists directories under the root that are not registered worktrees.
// They are reported only; nothing is deleted.
func (m *Manager) Stale(ctx context.Context) ([]string, error) {
	// Serialize with Create/Remove: a worktree directory exists briefly before
	// Git registers it, and must not be reported as stale in that window.
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := m.List(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, wt := range list {
		known[wt.Path] = true
	}
	entries, err := os.ReadDir(m.Root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, en := range entries {
		if !en.IsDir() {
			continue
		}
		p := filepath.Join(m.Root, en.Name())
		if !known[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}
