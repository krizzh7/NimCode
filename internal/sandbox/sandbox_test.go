package sandbox

import (
	"context"
	"strings"
	"testing"
	"time"
)

func runner(t *testing.T) *Runner {
	t.Helper()
	return &Runner{Dir: t.TempDir(), Timeout: 5 * time.Second, MaxBytes: 64 << 10, Shell: "bash"}
}

func TestRunSuccess(t *testing.T) {
	r := runner(t)
	res := r.Run(context.Background(), "echo hello && echo err >&2")
	if res.Failed() {
		t.Fatalf("failed: %+v", res)
	}
	if !strings.Contains(res.Stdout, "hello") || !strings.Contains(res.Stderr, "err") {
		t.Fatalf("stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit %d", res.ExitCode)
	}
}

func TestRunExitCode(t *testing.T) {
	r := runner(t)
	res := r.Run(context.Background(), "exit 7")
	if res.ExitCode != 7 {
		t.Fatalf("exit %d", res.ExitCode)
	}
}

func TestRunTimeoutKillsChildren(t *testing.T) {
	r := runner(t)
	r.Timeout = 200 * time.Millisecond
	start := time.Now()
	res := r.Run(context.Background(), "sleep 5 & wait")
	if !res.TimedOut {
		t.Fatalf("expected timeout: %+v", res)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timeout did not return promptly: %s", time.Since(start))
	}
}

func TestRunCancellation(t *testing.T) {
	r := runner(t)
	r.Timeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	res := r.Run(ctx, "sleep 5")
	if !res.Cancelled {
		t.Fatalf("expected cancellation: %+v", res)
	}
}

func TestOutputLimit(t *testing.T) {
	r := runner(t)
	r.MaxBytes = 100
	res := r.Run(context.Background(), "yes x | head -n 1000")
	if !res.Truncated {
		t.Fatal("expected truncation")
	}
	if len(res.Stdout) > 200 {
		t.Fatalf("output not bounded: %d", len(res.Stdout))
	}
}

func TestRunsInWorkspace(t *testing.T) {
	r := runner(t)
	res := r.Run(context.Background(), "pwd")
	if !strings.Contains(res.Stdout, r.Dir) {
		t.Fatalf("wrong dir: %q want %q", res.Stdout, r.Dir)
	}
}
