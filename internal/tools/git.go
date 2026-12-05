package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func requireGit(e *Executor) error {
	if e.Git == nil {
		return errors.New("not a git repository")
	}
	return nil
}

func gitStatusSpec() spec {
	return spec{
		name:        "git_status",
		description: "Show the current branch and working tree status.",
		class:       permissionsClassRead,
		params:      objectSchema(map[string]any{}),
		run: func(ctx context.Context, e *Executor, _ map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			branch, files, err := e.Git.Status(ctx)
			if err != nil {
				return Result{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "branch: %s\n", branch)
			if len(files) == 0 {
				b.WriteString("working tree clean")
			} else {
				for _, f := range files {
					fmt.Fprintf(&b, "%s %s\n", f.Status, f.Path)
				}
			}
			return Result{Output: b.String()}, nil
		},
	}
}

func gitDiffSpec() spec {
	return spec{
		name:        "git_diff",
		description: "Show the current uncommitted diff.",
		class:       permissionsClassRead,
		params:      objectSchema(map[string]any{}),
		run: func(ctx context.Context, e *Executor, _ map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			d, err := e.Git.Diff(ctx, false)
			if err != nil {
				return Result{}, err
			}
			if strings.TrimSpace(d) == "" {
				return Result{Output: "no changes"}, nil
			}
			return Result{Output: d}, nil
		},
	}
}

func gitLogSpec() spec {
	return spec{
		name:        "git_log",
		description: "Show recent commits.",
		class:       permissionsClassRead,
		params: objectSchema(map[string]any{
			"limit": intProp("number of commits (default 10, max 200)"),
		}),
		run: func(ctx context.Context, e *Executor, args map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			out, err := e.Git.Log(ctx, intArg(args, "limit", 10))
			if err != nil {
				return Result{}, err
			}
			return Result{Output: strings.TrimSpace(out)}, nil
		},
	}
}

func gitBranchSpec() spec {
	return spec{
		name:        "git_branch",
		description: "List local branches and show the current one.",
		class:       permissionsClassRead,
		params:      objectSchema(map[string]any{}),
		run: func(ctx context.Context, e *Executor, _ map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			cur, err := e.Git.Branch(ctx)
			if err != nil {
				return Result{}, err
			}
			branches, err := e.Git.ListBranches(ctx)
			if err != nil {
				return Result{}, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "current: %s\n", cur)
			for _, br := range branches {
				mark := "  "
				if br == cur {
					mark = "* "
				}
				b.WriteString(mark + br + "\n")
			}
			return Result{Output: strings.TrimRight(b.String(), "\n")}, nil
		},
	}
}

func gitCreateBranchSpec() spec {
	return spec{
		name:        "git_create_branch",
		description: "Create and check out a new Git branch.",
		class:       permissionsClassGitWrite,
		params: objectSchema(map[string]any{
			"name": stringProp("new branch name"),
		}, "name"),
		run: func(ctx context.Context, e *Executor, args map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			name := str(args, "name")
			if err := e.Git.CreateBranch(ctx, name); err != nil {
				return Result{}, err
			}
			return Result{Output: "created and checked out branch " + name}, nil
		},
	}
}

func gitCommitSpec() spec {
	return spec{
		name:        "git_commit",
		description: "Stage all working tree changes and create a commit. Requires approval.",
		class:       permissionsClassGitWrite,
		params: objectSchema(map[string]any{
			"message": stringProp("commit message"),
		}, "message"),
		run: func(ctx context.Context, e *Executor, args map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			if err := e.Git.Stage(ctx); err != nil {
				return Result{}, err
			}
			sha, err := e.Git.Commit(ctx, str(args, "message"))
			if err != nil {
				return Result{}, err
			}
			return Result{Output: "committed " + sha}, nil
		},
	}
}

func gitRestoreCheckpointSpec() spec {
	return spec{
		name:        "git_restore_checkpoint",
		description: "Restore the working tree from a checkpoint. Overwrites uncommitted changes and always requires explicit approval.",
		class:       permissionsClassGitWrite,
		params: objectSchema(map[string]any{
			"checkpoint_id": stringProp("checkpoint id from refs/nimcode/checkpoints"),
		}, "checkpoint_id"),
		run: func(ctx context.Context, e *Executor, args map[string]any) (Result, error) {
			if err := requireGit(e); err != nil {
				return Result{}, err
			}
			id := str(args, "checkpoint_id")
			if err := e.Git.RestoreCheckpoint(ctx, id); err != nil {
				return Result{}, err
			}
			return Result{Output: "restored checkpoint " + id}, nil
		},
	}
}
