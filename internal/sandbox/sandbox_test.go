package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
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

// fakeDocker installs a docker executable that records its arguments and
// emulates a container run. It returns the path of the argument log.
func fakeDocker(t *testing.T, exit int) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$@" > "$DOCKER_ARGS_FILE"
echo fake-docker-stdout
echo fake-docker-stderr >&2
exit ${FAKE_DOCKER_EXIT:-0}
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DOCKER_ARGS_FILE", filepath.Join(dir, "args"))
	t.Setenv("FAKE_DOCKER_EXIT", strconv.Itoa(exit))
	return filepath.Join(dir, "args")
}

func readArgs(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func hasArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

func TestDockerIsolationArguments(t *testing.T) {
	logPath := fakeDocker(t, 0)
	r := &Runner{
		Dir:      t.TempDir(),
		Timeout:  5 * time.Second,
		MaxBytes: 64 << 10,
		Docker: DockerOptions{
			Enabled: true, Image: "alpine:3.20", Memory: "256m", CPUs: "0.5",
			Shell: "sh", Network: false,
		},
	}
	res := r.Run(context.Background(), "echo hi")
	if res.Failed() {
		t.Fatalf("failed: %+v", res)
	}
	if !res.Container {
		t.Fatal("result not marked as container execution")
	}
	if !strings.Contains(res.Stdout, "fake-docker-stdout") || !strings.Contains(res.Stderr, "fake-docker-stderr") {
		t.Fatalf("stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
	args := readArgs(t, logPath)
	for _, flag := range []string{"run", "--rm", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges"} {
		if flag == "ALL" {
			continue
		}
		if !hasArg(args, flag) {
			t.Fatalf("missing %s in %v", flag, args)
		}
	}
	if !hasPair(args, "--cap-drop", "ALL") {
		t.Fatalf("capabilities not dropped: %v", args)
	}
	if !hasPair(args, "--security-opt", "no-new-privileges") {
		t.Fatalf("no-new-privileges missing: %v", args)
	}
	if !hasPair(args, "--network", "none") {
		t.Fatalf("network not disabled: %v", args)
	}
	if !hasPair(args, "--memory", "256m") || !hasPair(args, "--cpus", "0.5") {
		t.Fatalf("resource limits missing: %v", args)
	}
	if !hasPair(args, "-v", r.Dir+":/workspace:rw") {
		t.Fatalf("workspace mount missing: %v", args)
	}
	if !hasPair(args, "-w", "/workspace") {
		t.Fatalf("workdir missing: %v", args)
	}
	if !hasPair(args, "--user", "65534:65534") {
		t.Fatalf("user missing: %v", args)
	}
	if hasArg(args, "--privileged") {
		t.Fatal("privileged container requested")
	}
	for _, a := range args {
		if strings.Contains(a, "docker.sock") {
			t.Fatalf("docker socket exposed: %v", args)
		}
		if a == "/:/host" || a == "/:" {
			t.Fatalf("host root mounted: %v", args)
		}
	}
	tail := args[len(args)-4:]
	if tail[0] != "alpine:3.20" || tail[1] != "sh" || tail[2] != "-lc" {
		t.Fatalf("container command tail: %v", tail)
	}
	if tail[3] != "echo hi" {
		t.Fatalf("command not passed intact: %q", tail[3])
	}
}

func TestDockerNetworkOptIn(t *testing.T) {
	logPath := fakeDocker(t, 0)
	r := &Runner{Dir: t.TempDir(), Timeout: 5 * time.Second, Docker: DockerOptions{Enabled: true, Image: "alpine", Network: true, Shell: "sh"}}
	r.Run(context.Background(), "true")
	if !hasPair(readArgs(t, logPath), "--network", "bridge") {
		t.Fatal("network opt-in not honored")
	}
}

func TestDockerMissingBinaryReported(t *testing.T) {
	r := &Runner{Dir: t.TempDir(), Timeout: 5 * time.Second, Docker: DockerOptions{Enabled: true, Image: "alpine", Shell: "sh"}}
	t.Setenv("PATH", t.TempDir())
	res := r.Run(context.Background(), "true")
	if !res.Failed() {
		t.Fatalf("missing docker should fail: %+v", res)
	}
	if !strings.Contains(strings.ToLower(res.Stderr), "executable file not found") &&
		!strings.Contains(strings.ToLower(res.Stderr), "docker") {
		t.Fatalf("error not explained: %q", res.Stderr)
	}
}

func TestScrubEnvRemovesSecrets(t *testing.T) {
	r := runner(t)
	r.ScrubEnv = []string{"NIMCODE_TEST_SECRET"}
	t.Setenv("NIMCODE_TEST_SECRET", "super-secret-value")
	t.Setenv("NIMCODE_TEST_KEEP", "keep-me")
	res := r.Run(context.Background(), `printf 'secret=%s keep=%s' "${NIMCODE_TEST_SECRET:-absent}" "${NIMCODE_TEST_KEEP:-missing}"`)
	if strings.Contains(res.Stdout, "super-secret-value") {
		t.Fatalf("secret leaked to child: %q", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "secret=absent") || !strings.Contains(res.Stdout, "keep=keep-me") {
		t.Fatalf("unexpected env: %q", res.Stdout)
	}
}
