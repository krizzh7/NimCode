// Package sandbox executes shell commands for the agent.
//
// Two clearly different environments are supported:
//
//   - Host execution: an ordinary subprocess in the workspace directory. This
//     is NOT a sandbox. It is the default and requires approval.
//   - Docker isolation: the command runs in a disposable container that mounts
//     only the workspace, drops capabilities, applies resource limits, and has
//     no network unless explicitly enabled.
package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// DockerOptions configures container isolation.
type DockerOptions struct {
	Enabled bool
	Image   string
	Network bool
	Memory  string
	CPUs    string
	Shell   string // bash or sh
}

// Result is the outcome of one command.
type Result struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	Duration  time.Duration
	TimedOut  bool
	Cancelled bool
	Truncated bool
	Container bool
}

// Failed reports whether the command did not exit successfully.
func (r Result) Failed() bool { return r.ExitCode != 0 || r.TimedOut || r.Cancelled }

// Runner executes commands in a workspace.
type Runner struct {
	Dir      string
	Timeout  time.Duration
	MaxBytes int
	Shell    string
	Docker   DockerOptions
	// ScrubEnv lists environment variable names removed from child processes
	// (for example provider API keys that a build script must not inherit).
	ScrubEnv []string
}

// Environment describes where a command would run, for approval prompts.
func (r *Runner) Environment() string {
	if r.Docker.Enabled {
		return "docker container (" + r.Docker.Image + "), workspace mounted at /workspace"
	}
	return "host shell (not sandboxed), working directory " + r.Dir
}

// Run executes command. Cancellation kills the whole process group.
func (r *Runner) Run(ctx context.Context, command string) Result {
	start := time.Now()
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	max := r.MaxBytes
	if max <= 0 {
		max = 256 << 10
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var args []string
	var name string
	if r.Docker.Enabled {
		name, args = r.dockerArgs(command)
	} else {
		shell := r.Shell
		if shell == "" {
			shell = "bash"
		}
		name = shell
		args = []string{"-lc", command}
	}

	cmd := exec.CommandContext(rctx, name, args...)
	cmd.Dir = r.Dir
	cmd.Env = scrubEnv(os.Environ(), r.ScrubEnv)
	// Cancellation must reach children, not just the shell.
	configureProcess(cmd)
	cmd.WaitDelay = 5 * time.Second

	outBuf := &limitedBuffer{max: max}
	errBuf := &limitedBuffer{max: max}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf

	err := cmd.Run()
	dur := time.Since(start)
	res := Result{
		Stdout:    outBuf.String(),
		Stderr:    errBuf.String(),
		Duration:  dur,
		Truncated: outBuf.truncated() || errBuf.truncated(),
		Container: r.Docker.Enabled,
	}
	switch {
	case errors.Is(rctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		res.TimedOut = true
		res.ExitCode = 124
		res.Stderr = strings.TrimSpace(res.Stderr + "\ncommand timed out")
	case ctx.Err() != nil:
		res.Cancelled = true
		res.ExitCode = 130
	default:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			res.ExitCode = exit.ExitCode()
		} else if err != nil {
			res.ExitCode = 1
			res.Stderr = strings.TrimSpace(res.Stderr + "\n" + err.Error())
		}
	}
	return res
}

func (r *Runner) dockerArgs(command string) (string, []string) {
	shell := r.Docker.Shell
	if shell == "" {
		shell = "bash"
	}
	image := r.Docker.Image
	if image == "" {
		image = "debian:bookworm-slim"
	}
	network := "none"
	if r.Docker.Network {
		network = "bridge"
	}
	memory := r.Docker.Memory
	if memory == "" {
		memory = "512m"
	}
	cpus := r.Docker.CPUs
	if cpus == "" {
		cpus = "1"
	}
	args := []string{
		"run", "--rm", "-i",
		"--network", network,
		"--memory", memory,
		"--cpus", cpus,
		"--pids-limit", "256",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,size=64m",
		"-v", r.Dir + ":/workspace:rw",
		"-w", "/workspace",
		"--user", "65534:65534",
		image,
		shell, "-lc", command,
	}
	return "docker", args
}

// limitedBuffer keeps the first max bytes written and discards the rest.
type limitedBuffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	max  int
	over bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - b.buf.Len()
	if room > 0 {
		if len(p) <= room {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:room])
			b.over = true
		}
	} else if len(p) > 0 {
		b.over = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if b.over {
		s += fmt.Sprintf("\n[output truncated at %d bytes]", b.max)
	}
	return s
}

func (b *limitedBuffer) truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.over
}

// scrubEnv removes named variables from an environment list.
func scrubEnv(env []string, names []string) []string {
	if len(names) == 0 {
		return env
	}
	drop := make(map[string]bool, len(names))
	for _, n := range names {
		if n != "" {
			drop[n] = true
		}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if !drop[name] {
			out = append(out, kv)
		}
	}
	return out
}
