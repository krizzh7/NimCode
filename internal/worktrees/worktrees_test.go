package worktrees

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
	m, _ := New(repoDir, root)
	orphan := filepath.Join(root, "orphan")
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
