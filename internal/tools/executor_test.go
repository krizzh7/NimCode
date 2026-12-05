package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/gitx"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/sandbox"
	"github.com/nimcode/nimcode/internal/workspace"
)

func newExec(t *testing.T) (*Executor, *permissions.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	perm := permissions.NewEngine()
	perm.SetAuto(true)
	e := &Executor{
		WS:          ws,
		Perm:        perm,
		Shell:       &sandbox.Runner{Dir: ws.Root, Timeout: 5 * time.Second, MaxBytes: 64 << 10},
		MaxOutput:   1 << 20,
		ToolTimeout: 10 * time.Second,
		Exclude:     []string{".git"},
	}
	if repo, ok := gitx.Detect(ws.Root); ok {
		e.Git = repo
	}
	return e, perm, dir
}

func call(e *Executor, name, args string) Outcome {
	return e.Execute(context.Background(), Call{ID: "call-1", Name: name, Arguments: args})
}

func TestWriteReadEditRoundTrip(t *testing.T) {
	e, _, _ := newExec(t)
	out := call(e, "write_file", `{"path":"pkg/a.go","content":"package pkg\n\nfunc A() {}\n"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	if out.Result.Diff == "" || !strings.Contains(out.Result.Diff, "+func A()") {
		t.Fatalf("missing diff: %q", out.Result.Diff)
	}
	out = call(e, "read_file", `{"path":"pkg/a.go"}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "func A()") {
		t.Fatalf("read: %v %q", out.Err, out.Result.Output)
	}
	out = call(e, "edit_file", `{"path":"pkg/a.go","old_text":"func A() {}","new_text":"func B() {}"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	out = call(e, "read_file", `{"path":"pkg/a.go","start_line":3,"end_line":3}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "func B()") {
		t.Fatalf("range read: %v %q", out.Err, out.Result.Output)
	}
}

func TestEditAmbiguousAndMissing(t *testing.T) {
	e, _, _ := newExec(t)
	call(e, "write_file", `{"path":"x.txt","content":"dup\ndup\n"}`)
	out := call(e, "edit_file", `{"path":"x.txt","old_text":"dup","new_text":"x"}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "occurs 2 times") {
		t.Fatalf("ambiguous edit: %v", out.Err)
	}
	out = call(e, "edit_file", `{"path":"x.txt","old_text":"absent","new_text":"x"}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "not found") {
		t.Fatalf("missing edit: %v", out.Err)
	}
}

func TestTraversalDenied(t *testing.T) {
	e, _, _ := newExec(t)
	out := call(e, "read_file", `{"path":"../../etc/passwd"}`)
	if out.Err == nil || !errors.Is(out.Err, workspace.ErrOutside) {
		t.Fatalf("traversal not rejected: %v", out.Err)
	}
}

func TestPermissionDeniedInPlanMode(t *testing.T) {
	e, perm, _ := newExec(t)
	perm.SetMode(permissions.ModePlan)
	out := call(e, "write_file", `{"path":"a.txt","content":"x"}`)
	var denied *DeniedError
	if !errors.As(out.Err, &denied) {
		t.Fatalf("expected denial, got %v", out.Err)
	}
	if _, err := os.Stat(filepath.Join(e.WS.Root, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("denied write still created the file")
	}
	// Reads remain allowed.
	if out := call(e, "read_file", `{"path":"missing.txt"}`); out.Err == nil {
		t.Fatal("expected missing-file error")
	}
}

func TestDestructiveShellNotAutoApproved(t *testing.T) {
	e, _, _ := newExec(t)
	out := call(e, "run_bash", `{"command":"rm -rf ./nothing-here"}`)
	var denied *DeniedError
	if !errors.As(out.Err, &denied) {
		t.Fatalf("destructive command was not denied: %v", out.Err)
	}
}

func TestShellExecutionAndExitCode(t *testing.T) {
	e, _, dir := newExec(t)
	out := call(e, "run_bash", `{"command":"echo hi > made.txt && cat made.txt"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	if out.Result.ExitCode == nil || *out.Result.ExitCode != 0 {
		t.Fatalf("exit: %v", out.Result.ExitCode)
	}
	if !strings.Contains(out.Result.Output, "hi") {
		t.Fatalf("output: %q", out.Result.Output)
	}
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); err != nil {
		t.Fatal("command did not run in workspace")
	}
	out = call(e, "run_bash", `{"command":"exit 3"}`)
	if out.Err != nil || out.Result.ExitCode == nil || *out.Result.ExitCode != 3 {
		t.Fatalf("exit code: %v %v", out.Err, out.Result.ExitCode)
	}
}

func TestShellTimeout(t *testing.T) {
	e, _, _ := newExec(t)
	e.Shell.Timeout = 150 * time.Millisecond
	out := call(e, "run_bash", `{"command":"sleep 5"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	if out.Result.ExitCode == nil || *out.Result.ExitCode != 124 {
		t.Fatalf("expected timeout exit 124: %v", out.Result.ExitCode)
	}
	if !strings.Contains(out.Result.Output, "timed out") {
		t.Fatalf("output: %q", out.Result.Output)
	}
}

func TestMalformedArguments(t *testing.T) {
	e, _, _ := newExec(t)
	cases := []struct{ args, want string }{
		{`not json`, "malformed"},
		{`{"path": 3}`, "must be a string"},
		{`{"path":"a","extra":1}`, "unknown field"},
		{`{}`, "missing required"},
		{`{"path":"a"} trailing`, "malformed"},
	}
	for _, c := range cases {
		out := call(e, "read_file", c.args)
		if out.Err == nil || !strings.Contains(out.Err.Error(), c.want) {
			t.Fatalf("args %q: got %v want %q", c.args, out.Err, c.want)
		}
	}
	out := call(e, "no_such_tool", `{}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "unknown tool") {
		t.Fatalf("unknown tool: %v", out.Err)
	}
}

func TestListAndSearch(t *testing.T) {
	e, _, _ := newExec(t)
	call(e, "write_file", `{"path":"src/a.go","content":"package a\nfunc Needle() {}\n"}`)
	call(e, "write_file", `{"path":"src/b.go","content":"package b\n"}`)
	out := call(e, "list_files", `{"path":"src","max_depth":2}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "a.go") || !strings.Contains(out.Result.Output, "b.go") {
		t.Fatalf("list: %v %q", out.Err, out.Result.Output)
	}
	out = call(e, "search_files", `{"pattern":"Needle"}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "src/a.go:2") {
		t.Fatalf("search: %v %q", out.Err, out.Result.Output)
	}
	out = call(e, "search_files", `{"pattern":"("}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "invalid pattern") {
		t.Fatalf("bad regexp: %v", out.Err)
	}
}

func TestGitTools(t *testing.T) {
	e, _, dir := newExec(t)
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
	repo, ok := gitx.Detect(dir)
	if !ok {
		t.Fatal("detect")
	}
	e.Git = repo

	out := call(e, "write_file", `{"path":"f.txt","content":"v1\n"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	out = call(e, "git_status", `{}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "f.txt") {
		t.Fatalf("status: %v %q", out.Err, out.Result.Output)
	}
	out = call(e, "git_commit", `{"message":"initial"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	out = call(e, "git_log", `{"limit":5}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "initial") {
		t.Fatalf("log: %v %q", out.Err, out.Result.Output)
	}
	out = call(e, "git_create_branch", `{"name":"topic"}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	out = call(e, "git_branch", `{}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "topic") {
		t.Fatalf("branch: %v %q", out.Err, out.Result.Output)
	}
	out = call(e, "git_diff", `{}`)
	if out.Err != nil {
		t.Fatal(out.Err)
	}
}

func TestCheckpointRestoreRequiresExplicitAllow(t *testing.T) {
	e, _, dir := newExec(t)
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
	repo, _ := gitx.Detect(dir)
	e.Git = repo
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644)
	id, err := repo.Checkpoint(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := call(e, "git_restore_checkpoint", `{"checkpoint_id":"`+id+`"}`)
	var denied *DeniedError
	if !errors.As(out.Err, &denied) {
		t.Fatalf("checkpoint restore was not denied by auto mode: %v", out.Err)
	}
}

func TestNoGitRepo(t *testing.T) {
	e, _, _ := newExec(t)
	out := call(e, "git_status", `{}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "not a git repository") {
		t.Fatalf("got %v", out.Err)
	}
}

func TestDefinitionsAndNames(t *testing.T) {
	e, _, _ := newExec(t)
	defs := e.Definitions()
	if len(defs) != 13 {
		t.Fatalf("expected 13 tools, got %d", len(defs))
	}
	for _, n := range e.Names() {
		found := false
		for _, d := range defs {
			if d.Name == n {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing from definitions", n)
		}
	}
}
