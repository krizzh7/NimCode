package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func repo(t *testing.T) (*Repo, string) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "config", "user.email", "test@example.com")
	git(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-qm", "initial")
	r, ok := Detect(dir)
	if !ok {
		t.Fatal("repo not detected")
	}
	return r, dir
}

func TestDetectAndStatus(t *testing.T) {
	r, dir := repo(t)
	branch, files, err := r.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if branch == "" || len(files) != 0 {
		t.Fatalf("branch=%q files=%v", branch, files)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, files, _ = r.Status(context.Background())
	if len(files) != 1 || files[0].Path != "a.txt" {
		t.Fatalf("files: %v", files)
	}
}

func TestNotRepo(t *testing.T) {
	if _, ok := Detect(t.TempDir()); ok {
		t.Fatal("plain dir detected as repo")
	}
}

func TestBranchesAndCommit(t *testing.T) {
	r, dir := repo(t)
	ctx := context.Background()
	if err := r.CreateBranch(ctx, "feature/x"); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.Branch(ctx); b != "feature/x" {
		t.Fatalf("branch %s", b)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Stage(ctx); err != nil {
		t.Fatal(err)
	}
	sha, err := r.Commit(ctx, "add b")
	if err != nil || sha == "" {
		t.Fatalf("commit: %s %v", sha, err)
	}
	log, err := r.Log(ctx, 5)
	if err != nil || !strings.Contains(log, "add b") {
		t.Fatalf("log: %q %v", log, err)
	}
}

func TestCheckpointAndRestore(t *testing.T) {
	r, dir := repo(t)
	ctx := context.Background()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, err := r.Checkpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := r.ListCheckpoints(ctx)
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatalf("checkpoints %v %v", ids, err)
	}
	if err := os.WriteFile(p, []byte("later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.RestoreCheckpoint(ctx, id); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "changed\n" {
		t.Fatalf("restore produced %q", got)
	}
	if err := r.RestoreCheckpoint(ctx, "../bad"); err == nil {
		t.Fatal("invalid checkpoint id accepted")
	}
}

func TestInvalidBranchRejected(t *testing.T) {
	r, _ := repo(t)
	for _, name := range []string{"", "-x", "a b", "a..b", "a~b"} {
		if err := r.CreateBranch(context.Background(), name); err == nil {
			t.Fatalf("branch %q accepted", name)
		}
	}
}
