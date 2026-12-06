// Package merge performs three-way merges for integration conflict handling.
//
// It uses git merge-file, which is available wherever NimCode's Git features
// are. A conflicted result is returned with markers and a conflict count; it
// is never treated as a clean merge.
package merge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Result is a merge outcome.
type Result struct {
	Merged    []byte
	Clean     bool
	Conflicts int
}

// Files merges ours and theirs relative to their common base.
func Files(ctx context.Context, base, ours, theirs []byte) (Result, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return Result{}, fmt.Errorf("git is required for three-way merge: %w", err)
	}
	dir, err := os.MkdirTemp("", "nimcode-merge-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(dir)
	paths := make([]string, 3)
	for i, content := range [][]byte{ours, base, theirs} {
		paths[i] = filepath.Join(dir, []string{"ours", "base", "theirs"}[i])
		if err := os.WriteFile(paths[i], content, 0o600); err != nil {
			return Result{}, err
		}
	}
	cmd := exec.CommandContext(ctx, "git", "merge-file", "-p", "--diff3",
		"-L", "ours", "-L", "base", "-L", "theirs",
		paths[0], paths[1], paths[2])
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	res := Result{Merged: stdout.Bytes(), Clean: runErr == nil}
	if runErr == nil {
		return res, nil
	}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) {
		code := exit.ExitCode()
		// git merge-file exits with the number of conflicts (positive, <128).
		if code > 0 && code < 128 {
			res.Conflicts = code
			if markers := bytes.Count(stdout.Bytes(), []byte("<<<<<<<")); markers != code {
				return res, fmt.Errorf("merge reported %d conflict(s) but produced %d marker(s)", code, markers)
			}
			return res, nil
		}
	}
	return Result{}, fmt.Errorf("git merge-file: %w: %s", runErr, strings.TrimSpace(stderr.String()))
}
