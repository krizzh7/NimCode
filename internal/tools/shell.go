package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/permissions"
)

const (
	permissionsClassRead     = permissions.ClassRead
	permissionsClassWrite    = permissions.ClassWrite
	permissionsClassExec     = permissions.ClassExec
	permissionsClassGitWrite = permissions.ClassGitWrite
)

func runBashSpec() spec {
	return spec{
		name:        "run_bash",
		description: "Run a shell command in the workspace. Requires approval unless the policy allows it. 30s default timeout, output is bounded.",
		class:       permissionsClassExec,
		params: objectSchema(map[string]any{
			"command": stringProp("shell command to execute"),
		}, "command"),
		run: runBash,
	}
}

func runBash(ctx context.Context, e *Executor, args map[string]any) (Result, error) {
	command := str(args, "command")
	if strings.TrimSpace(command) == "" {
		return Result{}, fmt.Errorf("command is empty")
	}
	if e.Shell == nil {
		return Result{}, fmt.Errorf("shell execution is not configured")
	}
	r := e.Shell.Run(ctx, command)
	var b strings.Builder
	if strings.TrimSpace(r.Stdout) != "" {
		b.WriteString("stdout:\n")
		b.WriteString(strings.TrimRight(r.Stdout, "\n"))
		b.WriteString("\n")
	}
	if strings.TrimSpace(r.Stderr) != "" {
		b.WriteString("stderr:\n")
		b.WriteString(strings.TrimRight(r.Stderr, "\n"))
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		b.WriteString("(no output)\n")
	}
	if r.TimedOut {
		b.WriteString("status: timed out\n")
	} else if r.Cancelled {
		b.WriteString("status: cancelled\n")
	}
	env := "host"
	if r.Container {
		env = "container"
	}
	fmt.Fprintf(&b, "environment: %s\nduration: %s", env, r.Duration.Round(1e6))
	code := r.ExitCode
	return Result{Output: b.String(), ExitCode: &code, Duration: r.Duration, Truncated: r.Truncated}, nil
}
