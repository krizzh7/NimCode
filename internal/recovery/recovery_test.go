package recovery

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nimcode/nimcode/internal/workspace"
)

func newEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	root := t.TempDir()
	ws, err := workspace.Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	return New(ws, t.TempDir(), nil, nil), root
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, rel))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

func TestRecoverRestoresOnlyTaskChanges(t *testing.T) {
	e, root := newEngine(t)
	write(t, root, "a.go", "package a // baseline\n")
	write(t, root, "keep.txt", "user work\n")
	write(t, root, "doomed.txt", "delete me\n")

	task, err := e.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Simulate agent changes.
	write(t, root, "a.go", "package a // agent\n")
	write(t, root, "new.go", "package new\n")
	if err := os.Remove(filepath.Join(root, "doomed.txt")); err != nil {
		t.Fatal(err)
	}
	// A user change to an unrelated file during the task.
	write(t, root, "keep.txt", "user work plus more\n")
	task.RecordAgentPaths([]string{"a.go", "new.go", "doomed.txt"})

	plan, err := task.Finish(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Modified) != 1 || plan.Modified[0] != "a.go" {
		t.Fatalf("modified: %+v", plan)
	}
	if len(plan.Created) != 1 || plan.Created[0] != "new.go" {
		t.Fatalf("created: %+v", plan)
	}
	if len(plan.Deleted) != 1 || plan.Deleted[0] != "doomed.txt" {
		t.Fatalf("deleted: %+v", plan)
	}
	recovered, conflicts, err := task.Recover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("unexpected conflicts: %v", conflicts)
	}
	if len(recovered) != 3 {
		t.Fatalf("recovered: %v", recovered)
	}
	if got, _ := read(t, root, "a.go"); got != "package a // baseline\n" {
		t.Fatalf("a.go: %q", got)
	}
	if _, ok := read(t, root, "new.go"); ok {
		t.Fatal("agent-created file was not removed")
	}
	if got, _ := read(t, root, "doomed.txt"); got != "delete me\n" {
		t.Fatalf("deleted file not restored: %q", got)
	}
	if got, _ := read(t, root, "keep.txt"); got != "user work plus more\n" {
		t.Fatalf("unrelated user change lost: %q", got)
	}
}

func TestConflictAfterTaskIsPreserved(t *testing.T) {
	e, root := newEngine(t)
	write(t, root, "a.go", "baseline\n")
	task, err := e.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.go", "agent\n")
	task.RecordAgentPaths([]string{"a.go"})
	if _, err := task.Finish(false); err != nil {
		t.Fatal(err)
	}
	// The user edits the same file after the task ended.
	write(t, root, "a.go", "user edit after task\n")
	recovered, conflicts, err := task.Recover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 0 || len(conflicts) != 1 || conflicts[0] != "a.go" {
		t.Fatalf("recovered=%v conflicts=%v", recovered, conflicts)
	}
	if got, _ := read(t, root, "a.go"); got != "user edit after task\n" {
		t.Fatalf("user edit was lost: %q", got)
	}
}

func TestFinishSuccessDiscards(t *testing.T) {
	e, root := newEngine(t)
	write(t, root, "a.go", "x\n")
	task, err := e.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.go", "changed\n")
	plan, err := task.Finish(true)
	if err != nil || plan != nil {
		t.Fatalf("plan=%v err=%v", plan, err)
	}
	if _, err := os.Stat(task.dir); !os.IsNotExist(err) {
		t.Fatal("backups were not discarded")
	}
	ids, err := e.List()
	if err != nil || len(ids) != 0 {
		t.Fatalf("checkpoints left behind: %v %v", ids, err)
	}
}

func TestLoadFromDisk(t *testing.T) {
	e, root := newEngine(t)
	write(t, root, "a.go", "base\n")
	task, err := e.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "a.go", "agent\n")
	task.RecordAgentPaths([]string{"a.go"})
	if _, err := task.Finish(false); err != nil {
		t.Fatal(err)
	}
	ids, err := e.List()
	if err != nil || len(ids) != 1 || ids[0] != task.ID {
		t.Fatalf("list: %v %v", ids, err)
	}
	loaded, err := e.Load(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := loaded.Plan()
	if err != nil || len(plan.Restorable) != 1 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	recovered, _, err := loaded.Recover(context.Background())
	if err != nil || len(recovered) != 1 {
		t.Fatalf("recover: %v %v", recovered, err)
	}
	if got, _ := read(t, root, "a.go"); got != "base\n" {
		t.Fatalf("restored %q", got)
	}
}

func TestPreviouslyUntrackedFileRecovery(t *testing.T) {
	e, root := newEngine(t)
	// A file the user created before the task must survive a failed task.
	write(t, root, "user.txt", "mine\n")
	task, _ := e.Begin(context.Background())
	write(t, root, "user.txt", "mine plus agent\n")
	task.RecordAgentPaths([]string{"user.txt"})
	plan, err := task.Finish(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Modified) != 1 {
		t.Fatalf("plan: %+v", plan)
	}
	if _, _, err := task.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, _ := read(t, root, "user.txt"); got != "mine\n" {
		t.Fatalf("pre-task user content lost: %q", got)
	}
}

func TestInstallModeRestored(t *testing.T) {
	e, root := newEngine(t)
	p := filepath.Join(root, "run.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	task, _ := e.Begin(context.Background())
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, []byte("#!/bin/sh\necho x\n"), 0o600)
	task.RecordAgentPaths([]string{"run.sh"})
	if _, err := task.Finish(false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := task.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode not restored: %v", info.Mode().Perm())
	}
}
