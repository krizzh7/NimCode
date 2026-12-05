// Package gitx wraps safe Git operations for the agent.
//
// Every operation is an explicit subprocess with a fixed argument vector: no
// operation interpolates model output into a shell. Destructive operations are
// exposed separately and must be approved by the permission engine in the tool
// layer.
package gitx

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Repo is a Git working tree.
type Repo struct {
	Dir string
}

// Detect reports whether dir is inside a Git work tree and returns a Repo.
func Detect(dir string) (*Repo, bool) {
	r := &Repo{Dir: dir}
	if _, err := r.run(context.Background(), "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, false
	}
	return r, true
}

// ErrNotRepo reports a directory without Git.
var ErrNotRepo = errors.New("not a git repository")

func (r *Repo) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.Dir
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return out.String(), nil
}

// Branch returns the current branch name, or a short SHA when detached.
func (r *Repo) Branch(ctx context.Context) (string, error) {
	out, err := r.run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// StatusFile is one entry from git status --porcelain.
type StatusFile struct {
	Path   string
	Status string
}

// Status returns the working tree state.
func (r *Repo) Status(ctx context.Context) (branch string, files []StatusFile, err error) {
	out, err := r.run(ctx, "status", "--porcelain=v1", "-b")
	if err != nil {
		return "", nil, err
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			branch = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			if i := strings.Index(branch, "..."); i > 0 {
				branch = branch[:i]
			}
			continue
		}
		if len(line) < 4 {
			continue
		}
		files = append(files, StatusFile{Status: strings.TrimSpace(line[:2]), Path: strings.TrimSpace(line[3:])})
	}
	return branch, files, nil
}

// ChangedFiles lists paths with uncommitted changes.
func (r *Repo) ChangedFiles(ctx context.Context) ([]string, error) {
	_, files, err := r.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out, nil
}

// Diff returns the unstaged diff, or the staged diff when staged is set.
func (r *Repo) Diff(ctx context.Context, staged bool) (string, error) {
	args := []string{"diff", "--no-color"}
	if staged {
		args = append(args, "--staged")
	}
	out, err := r.run(ctx, args...)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		out, err = r.run(ctx, "diff", "--no-color", "HEAD")
		if err != nil {
			return "", nil // no commits yet
		}
	}
	return out, nil
}

// Show returns a commit patch.
func (r *Repo) Show(ctx context.Context, rev string) (string, error) {
	if rev == "" {
		rev = "HEAD"
	}
	return r.run(ctx, "show", "--no-color", "--stat", "--patch", rev)
}

// Log returns recent commit summaries.
func (r *Repo) Log(ctx context.Context, limit int) (string, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 200 {
		limit = 200
	}
	return r.run(ctx, "log", "--oneline", "--decorate", "-n", strconv.Itoa(limit))
}

// ListBranches returns local branch names.
func (r *Repo) ListBranches(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, "branch", "--format=%(refname:short)")
	if err != nil {
		return nil, err
	}
	var branches []string
	for _, b := range strings.Split(out, "\n") {
		if b = strings.TrimSpace(b); b != "" {
			branches = append(branches, b)
		}
	}
	return branches, nil
}

// CreateBranch creates and checks out a branch. It fails if the branch exists.
func (r *Repo) CreateBranch(ctx context.Context, name string) error {
	if err := validBranch(name); err != nil {
		return err
	}
	_, err := r.run(ctx, "checkout", "-b", name)
	return err
}

// Checkout switches to an existing branch.
func (r *Repo) Checkout(ctx context.Context, name string) error {
	if err := validBranch(name); err != nil {
		return err
	}
	_, err := r.run(ctx, "checkout", name)
	return err
}

// Stage stages paths (or everything when none are given).
func (r *Repo) Stage(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		_, err := r.run(ctx, "add", "-A")
		return err
	}
	args := append([]string{"add", "--"}, paths...)
	_, err := r.run(ctx, args...)
	return err
}

// Unstage removes paths from the index.
func (r *Repo) Unstage(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		_, err := r.run(ctx, "reset")
		return err
	}
	args := append([]string{"reset", "HEAD", "--"}, paths...)
	_, err := r.run(ctx, args...)
	return err
}

// Commit records the staged changes.
func (r *Repo) Commit(ctx context.Context, message string) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", errors.New("commit message is empty")
	}
	if _, err := r.run(ctx, "commit", "-m", message); err != nil {
		return "", err
	}
	sha, _ := r.run(ctx, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(sha), nil
}

// Checkpoint captures the current tracked working tree in a hidden ref and
// returns its identifier. Untracked files are not included (a documented
// limitation shared with git stash create).
func (r *Repo) Checkpoint(ctx context.Context) (string, error) {
	out, err := r.run(ctx, "stash", "create")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", errors.New("nothing to checkpoint")
	}
	id := time.Now().UTC().Format("20060102-150405") + "-" + sha[:8]
	ref := "refs/nimcode/checkpoints/" + id
	if _, err := r.run(ctx, "update-ref", ref, sha); err != nil {
		return "", err
	}
	return id, nil
}

// ListCheckpoints returns checkpoint identifiers, newest first.
func (r *Repo) ListCheckpoints(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, "for-each-ref", "--format=%(refname)", "refs/nimcode/checkpoints/")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			ids = append(ids, strings.TrimPrefix(line, "refs/nimcode/checkpoints/"))
		}
	}
	return ids, nil
}

// RestoreCheckpoint applies a checkpoint back onto the working tree,
// discarding current uncommitted tracked changes. This is destructive and
// therefore requires explicit approval at the tool layer.
func (r *Repo) RestoreCheckpoint(ctx context.Context, id string) error {
	if err := validCheckpointID(id); err != nil {
		return err
	}
	sha, err := r.run(ctx, "rev-parse", "refs/nimcode/checkpoints/"+id)
	if err != nil {
		return err
	}
	// Reset tracked changes so the stash applies cleanly. Untracked files are
	// left untouched. The human approved discarding uncommitted work.
	if _, err := r.run(ctx, "reset", "--hard", "-q", "HEAD"); err != nil {
		return err
	}
	_, err = r.run(ctx, "stash", "apply", strings.TrimSpace(sha))
	return err
}

func validBranch(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("branch name is empty")
	}
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t\n~^:?*[\\") || strings.Contains(name, "..") {
		return fmt.Errorf("invalid branch name %q", name)
	}
	return nil
}

func validCheckpointID(id string) error {
	if id == "" {
		return errors.New("checkpoint id is empty")
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return fmt.Errorf("invalid checkpoint id %q", id)
		}
	}
	return nil
}
