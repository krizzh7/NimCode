package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os/exec"
	"strings"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/integration"
	"github.com/nimcode/nimcode/internal/sessions"
)

// IntegrateSession brings another session's work or context into the active
// session. Modes: context (no file changes), shared (same workspace), worktree
// (plan, approve, apply).
func (a *App) IntegrateSession(ctx context.Context, sourceRef, mode string) (string, error) {
	if a.Session == nil {
		return "", fmt.Errorf("no active session")
	}
	src, err := a.Store.Find(ctx, sourceRef)
	if err != nil {
		return "", err
	}
	if src.ID == a.Session.ID {
		return "", fmt.Errorf("cannot integrate a session into itself")
	}
	switch mode {
	case "", "context":
		return a.integrateContextOnly(ctx, src)
	case "shared":
		return a.integrateShared(ctx, src)
	case "worktree":
		return a.integrateWorktree(ctx, src)
	default:
		return "", fmt.Errorf("unknown integration mode %q (use context, shared, or worktree)", mode)
	}
}

func (a *App) integrateContextOnly(ctx context.Context, src *sessions.Session) (string, error) {
	msgs, err := a.Store.Messages(ctx, src.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Context shared from %s (%s), mode=context-only. No files were changed.\n", src.Alias, src.ID)
	if a.Continuity != nil {
		if cp, interrupted, err := a.Continuity.Restore(ctx, src.ID); err == nil && cp != nil {
			fmt.Fprintf(&b, "Last checkpoint: state=%s interrupted=%v next=%s\n", cp.TaskState, interrupted, cp.NextAction)
			if len(cp.Decisions) > 0 {
				fmt.Fprintf(&b, "Decisions: %s\n", strings.Join(cp.Decisions, "; "))
			}
		}
	}
	var recent []string
	for i := len(msgs) - 1; i >= 0 && len(recent) < 6; i-- {
		if msgs[i].Role == conv.RoleUser || msgs[i].Role == conv.RoleAssistant {
			recent = append(recent, fmt.Sprintf("- [%s] %s", msgs[i].Role, truncateText(msgs[i].Content, 300)))
		}
	}
	for i := len(recent) - 1; i >= 0; i-- {
		b.WriteString(recent[i] + "\n")
	}
	summary := strings.TrimRight(b.String(), "\n")
	if err := a.deliverIntegration(ctx, src.ID, "context_share", summary); err != nil {
		return summary, err
	}
	return summary, nil
}

func (a *App) integrateShared(ctx context.Context, src *sessions.Session) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Shared-workspace integration from %s. Both sessions use %s; no files were copied.\n", src.Alias, a.WS.Root)
	if a.Git != nil {
		if branch, files, err := a.Git.Status(ctx); err == nil {
			fmt.Fprintf(&b, "Branch %s, %d modified file(s):\n", branch, len(files))
			for _, f := range files {
				fmt.Fprintf(&b, "- %s %s\n", f.Status, f.Path)
			}
		}
	}
	if a.Integration != nil && a.CurrentIntegrationGroupID() != "" {
		if res, err := a.Integration.Reservations(ctx, a.CurrentIntegrationGroupID()); err == nil {
			for _, r := range res {
				owner := r.SessionID
				flag := ""
				if r.SessionID == src.ID {
					flag = " (source holds this file)"
				} else if r.SessionID == a.Session.ID {
					flag = " (target holds this file)"
				}
				fmt.Fprintf(&b, "reserved: %s by %s%s\n", r.Path, owner, flag)
			}
		}
	}
	summary := strings.TrimRight(b.String(), "\n")
	if err := a.deliverIntegration(ctx, src.ID, "shared_update", summary); err != nil {
		return summary, err
	}
	return summary, nil
}

func (a *App) integrateWorktree(ctx context.Context, src *sessions.Session) (string, error) {
	gid := a.CurrentIntegrationGroupID()
	if gid == "" || a.Integration == nil {
		return "", fmt.Errorf("worktree integration requires an integration group; create one with /integrate create <name>")
	}
	mgr, err := a.WorktreeManager()
	if err != nil {
		return "", err
	}
	wt, err := mgr.Get(ctx, src.ID)
	if err != nil {
		return "", fmt.Errorf("source session has no worktree: %w", err)
	}
	diff, err := diffWorktree(ctx, wt.Path)
	if err != nil {
		return "", err
	}
	untracked, err := untrackedFiles(ctx, wt.Path)
	if err != nil {
		return "", err
	}
	if len(untracked) > 0 {
		return "", fmt.Errorf("source worktree %s has %d untracked file(s) that would be silently omitted: %s\ncommit, remove, or stage them before integrating",
			src.Alias, len(untracked), strings.Join(untracked, ", "))
	}
	changes, err := parseChanges(diff)
	if err != nil {
		return "", err
	}
	plan, err := a.Integration.CreatePlan(ctx, gid, "", changes)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Integration plan %s created: version %d, status %s, %d change(s), %d conflict(s).\nReview with /integrate plans, then /integrate approve %s and /integrate apply %s.",
		plan.ID, plan.Version, plan.Status, len(plan.Changes), len(plan.Conflicts), plan.ID, plan.ID), nil
}

// deliverIntegration sends a message to the active session, or appends it to
// the agent history when no group is active.
func (a *App) deliverIntegration(ctx context.Context, from, kind, body string) error {
	if a.Integration != nil && a.CurrentIntegrationGroupID() != "" {
		_, err := a.Integration.Send(ctx, a.CurrentIntegrationGroupID(), from, a.Session.ID, kind, body)
		return err
	}
	a.Agent.AppendHistory([]conv.Message{{Role: conv.RoleUser, Content: "[integration " + kind + "]\n" + body}})
	return nil
}

// ApproveIntegrationPlan records a human approval bound to the plan version.
func (a *App) ApproveIntegrationPlan(ctx context.Context, planID string) (*integration.Plan, error) {
	return a.Integration.ApprovePlan(ctx, planID, "user")
}

// ApplyIntegrationPlan applies an approved, unchanged plan with Git and rolls
// back on failure.
func (a *App) ApplyIntegrationPlan(ctx context.Context, planID string) (*integration.Plan, error) {
	return a.Integration.ExecutePlan(ctx, planID, &gitApplier{repo: a.WS.Root})
}

func untrackedFiles(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "--others", "--exclude-standard")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

func diffWorktree(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "diff", "HEAD", "--binary")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	return string(out), nil
}

func parseChanges(diff string) ([]integration.PlanChange, error) {
	var out []integration.PlanChange
	parts := strings.Split(diff, "\ndiff --git ")
	for i, part := range parts {
		if i > 0 {
			part = "diff --git " + part
		}
		if strings.TrimSpace(part) == "" {
			continue
		}
		// Keep the newline terminating each patch so multi-file plans apply.
		if !strings.HasSuffix(part, "\n") {
			part += "\n"
		}
		path, ok := diffHeaderPath(part)
		if !ok {
			return nil, fmt.Errorf("unsupported diff entry (cannot determine a path; quoted or unusual paths are rejected rather than omitted): %q", firstLine(part))
		}
		sum := sha256.Sum256([]byte(part))
		out = append(out, integration.PlanChange{Path: path, Source: "worktree", Diff: part, ContentHash: hex.EncodeToString(sum[:8])})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the worktree diff contained no applicable changes")
	}
	return out, nil
}

// diffHeaderPath takes the post-change path from "diff --git a/x b/y". This
// also covers deletions, renames, binary, and mode-only changes, which may not
// have a +++ line.
func diffHeaderPath(part string) (string, bool) {
	const prefix = "diff --git "
	line := firstLine(part)
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(line, prefix)
	idx := strings.LastIndex(rest, " b/")
	if idx < 0 {
		return "", false
	}
	p := strings.TrimSpace(rest[idx+3:])
	if p == "" || p == "/dev/null" || strings.Contains(p, `"`) {
		return "", false
	}
	return p, true
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// gitApplier applies plan diffs to a repository and can undo exactly what it
// applied.
type gitApplier struct {
	repo    string
	applied []integration.PlanChange
}

func (g *gitApplier) Apply(ctx context.Context, plan integration.Plan) error {
	for _, ch := range plan.Changes {
		if err := g.applyOne(ctx, ch, false); err != nil {
			return err
		}
		g.applied = append(g.applied, ch)
	}
	return nil
}

func (g *gitApplier) applyOne(ctx context.Context, ch integration.PlanChange, reverse bool) error {
	args := []string{"apply", "--whitespace=nowarn"}
	if reverse {
		args = append(args, "-R")
	}
	args = append(args, "-")
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.repo
	cmd.Stdin = strings.NewReader(ch.Diff)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply %s: %w: %s", ch.Path, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (g *gitApplier) Validate(ctx context.Context, plan integration.Plan) error {
	cmd := exec.CommandContext(ctx, "git", "diff", "--check")
	cmd.Dir = g.repo
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("diff validation: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (g *gitApplier) Rollback(ctx context.Context, plan integration.Plan) error {
	var errs []string
	for i := len(g.applied) - 1; i >= 0; i-- {
		if err := g.applyOne(ctx, g.applied[i], true); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("rollback incomplete: %s", strings.Join(errs, "; "))
	}
	return nil
}

func truncateText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
