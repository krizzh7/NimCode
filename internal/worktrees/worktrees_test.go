package worktrees

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "T")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	run("add", "-A")
	run("commit", "-qm", "init")
	return dir
}

func TestCreateInspectRemove(t *testing.T) {
	repoDir := repo(t)
	root := filepath.Join(t.TempDir(), "trees")
	m, err := New(repoDir, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wt, err := m.Create(ctx, "session-1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Branch != "nimcode/session-1" || !strings.HasPrefix(wt.Path, root) {
		t.Fatalf("worktree: %+v", wt)
	}
	// Paths are canonical; build the expectation from the canonical root, not
	// the possibly symlinked argument.
	expectedPath := filepath.Join(canonicalPath(t, m.Root), "session-1")
	if wt.Path != expectedPath {
		t.Fatalf("worktree path: got %s want %s", wt.Path, expectedPath)
	}
	if _, err := os.Stat(wt.Path); err != nil {
		t.Fatalf("worktree directory missing: %v", err)
	}
	if out, err := exec.Command("git", "-C", wt.Path, "symbolic-ref", "--short", "HEAD").Output(); err != nil || strings.TrimSpace(string(out)) != "nimcode/session-1" {
		t.Fatalf("worktree is not on its branch: %q %v", out, err)
	}
	if listed, err := m.List(ctx); err != nil || len(listed) != 1 || listed[0].Path != wt.Path {
		t.Fatalf("immediately after create, list=%+v err=%v", listed, err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "a.txt")); err != nil {
		t.Fatal("worktree does not contain the repository")
	}
	if _, err := m.Create(ctx, "session-1", "HEAD"); err == nil {
		t.Fatal("duplicate worktree accepted")
	}
	list, err := m.List(ctx)
	if err != nil || len(list) != 1 || list[0].SessionID != "session-1" {
		t.Fatalf("list: %+v %v", list, err)
	}
	dirty, files, err := m.Status(ctx, "session-1")
	if err != nil || dirty || len(files) != 0 {
		t.Fatalf("fresh status: %v %v %v", dirty, files, err)
	}
	os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("changed\n"), 0o644)
	dirty, files, _ = m.Status(ctx, "session-1")
	if !dirty || len(files) != 1 {
		t.Fatalf("dirty status: %v %v", dirty, files)
	}
	if err := m.Remove(ctx, "session-1", false); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("dirty removal not protected: %v", err)
	}
	if err := m.Remove(ctx, "session-1", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatal("worktree directory still present")
	}
	// The branch is preserved.
	out, _ := exec.Command("git", "-C", repoDir, "branch", "--list", "nimcode/session-1").Output()
	if !strings.Contains(string(out), "nimcode/session-1") {
		t.Fatalf("branch was deleted: %q", out)
	}
	// The main checkout is untouched.
	if _, err := os.Stat(filepath.Join(repoDir, "a.txt")); err != nil {
		t.Fatal("main checkout was affected")
	}
}

func TestLockAndValidation(t *testing.T) {
	repoDir := repo(t)
	root := filepath.Join(t.TempDir(), "trees")
	m, err := New(repoDir, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := m.Create(ctx, "../escape", "HEAD"); err == nil {
		t.Fatal("unsafe session id accepted")
	}
	os.WriteFile(filepath.Join(root, ".lock"), []byte("held"), 0o600)
	if _, err := m.Create(ctx, "session-1", "HEAD"); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatalf("lock not enforced: %v", err)
	}
	os.Remove(filepath.Join(root, ".lock"))
	if _, err := m.Create(ctx, "session-1", "HEAD"); err != nil {
		t.Fatalf("lock removal did not allow creation: %v", err)
	}
}

func TestStaleReportedNotDeleted(t *testing.T) {
	repoDir := repo(t)
	root := filepath.Join(t.TempDir(), "trees")
	m, err := New(repoDir, root)
	if err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(canonicalPath(t, m.Root), "orphan")
	os.MkdirAll(orphan, 0o755)
	os.WriteFile(filepath.Join(orphan, "keep.txt"), []byte("user data"), 0o644)
	stale, err := m.Stale(context.Background())
	if err != nil || len(stale) != 1 || stale[0] != orphan {
		t.Fatalf("stale: %v %v", stale, err)
	}
	if _, err := os.Stat(filepath.Join(orphan, "keep.txt")); err != nil {
		t.Fatal("stale detection deleted user data")
	}
}

func TestNotARepo(t *testing.T) {
	if _, err := New(t.TempDir(), ""); err == nil {
		t.Fatal("non-repository accepted")
	}
}

func TestConcurrentWorktreesAreIsolated(t *testing.T) {
	repoDir := repo(t)
	root := filepath.Join(t.TempDir(), "trees")
	m, err := New(repoDir, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	w1, err := m.Create(ctx, "session-1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := m.Create(ctx, "session-2", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, wt := range []*Worktree{w1, w2} {
		wt := wt
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Both sessions edit the same tracked path and add their own file.
			os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte(wt.SessionID+"\n"), 0o644)
			os.WriteFile(filepath.Join(wt.Path, wt.SessionID+".txt"), []byte("new\n"), 0o644)
		}()
	}
	wg.Wait()

	d1, _ := os.ReadFile(filepath.Join(w1.Path, "a.txt"))
	d2, _ := os.ReadFile(filepath.Join(w2.Path, "a.txt"))
	if string(d1) != "session-1\n" || string(d2) != "session-2\n" {
		t.Fatalf("worktrees overwrote each other: %q %q", d1, d2)
	}
	main, _ := os.ReadFile(filepath.Join(repoDir, "a.txt"))
	if string(main) != "one\n" {
		t.Fatalf("main checkout was modified: %q", main)
	}
	if _, err := os.Stat(filepath.Join(w1.Path, "session-2.txt")); !os.IsNotExist(err) {
		t.Fatal("session-2's file appeared in session-1's worktree")
	}
	dirty1, _, err := m.Status(ctx, "session-1")
	if err != nil || !dirty1 {
		t.Fatalf("session-1 status: %v %v", dirty1, err)
	}
	dirty2, _, err := m.Status(ctx, "session-2")
	if err != nil || !dirty2 {
		t.Fatalf("session-2 status: %v %v", dirty2, err)
	}
}

func TestSymlinkedRootIsCanonicalized(t *testing.T) {
	repoDir := repo(t)
	realRoot := filepath.Join(t.TempDir(), "real-trees")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias-trees")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	m, err := New(repoDir, alias)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := m.Create(ctx, "session-1", "HEAD"); err != nil {
		t.Fatal(err)
	}
	list, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].SessionID != "session-1" {
		t.Fatalf("worktree invisible through a symlinked root: %+v", list)
	}
	if _, err := m.Get(ctx, "session-1"); err != nil {
		t.Fatalf("lookup failed: %v", err)
	}
}

func TestConcurrentCreationAllRegistered(t *testing.T) {
	repoDir := repo(t)
	root := filepath.Join(t.TempDir(), "trees")
	m, err := New(repoDir, root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sessions := []string{"s1", "s2", "s3", "s4"}
	errs := make(chan error, len(sessions))
	var wg sync.WaitGroup
	for _, session := range sessions {
		session := session
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.Create(ctx, session, "HEAD")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := m.List(ctx)
	if err != nil || len(list) != len(sessions) {
		t.Fatalf("lost registrations: %d %v", len(list), err)
	}
	paths := map[string]bool{}
	for _, session := range sessions {
		wt, err := m.Get(ctx, session)
		if err != nil {
			t.Fatalf("%s not discoverable: %v", session, err)
		}
		if paths[wt.Path] {
			t.Fatalf("worktree path shared: %s", wt.Path)
		}
		paths[wt.Path] = true
	}
	// Removing one session must not affect the others.
	if err := m.Remove(ctx, "s1", false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, "s1"); err == nil {
		t.Fatal("removed session still listed")
	}
	for _, session := range sessions[1:] {
		if _, err := m.Get(ctx, session); err != nil {
			t.Fatalf("%s vanished after another removal: %v", session, err)
		}
	}
}

// canonicalPath resolves a path the same way the worktree manager does.
func canonicalPath(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestStaleSerializedWithMutations(t *testing.T) {
	repoDir := repo(t)
	m, err := New(repoDir, filepath.Join(t.TempDir(), "trees"))
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	done := make(chan struct{})
	go func() {
		_, _ = m.Stale(context.Background())
		close(done)
	}()
	select {
	case <-done:
		m.mu.Unlock()
		t.Fatal("Stale ran while a mutation held the lock")
	case <-time.After(100 * time.Millisecond):
	}
	m.mu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Stale did not complete after the lock was released")
	}
}
