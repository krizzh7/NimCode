// Package app wires the runtime pieces together for the TUI and headless CLI.
package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/config"
	ctxpkg "github.com/nimcode/nimcode/internal/context"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/gitx"
	"github.com/nimcode/nimcode/internal/metrics"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/provider/openai"
	"github.com/nimcode/nimcode/internal/sandbox"
	"github.com/nimcode/nimcode/internal/sessions"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/workspace"
)

// App is one running NimCode session.
type App struct {
	Cfg      *config.Config
	Provider provider.Provider
	WS       *workspace.Workspace
	Perm     *permissions.Engine
	Exec     *tools.Executor
	Agent    *agent.Agent
	Store    *sessions.Store
	Metrics  *metrics.Metrics
	Context  *ctxpkg.Manager
	Index    *ctxpkg.Index
	IndexErr error
	Git      *gitx.Repo
	Session  *sessions.Session
	Approver permissions.Approver

	mu         sync.Mutex
	saved      int
	lastInput  int
	lastOutput int
	closed     bool
}

// New builds the runtime. Indexing failures are recorded but do not prevent
// the agent from running, since file tools work without the index.
func New(ctx context.Context, cfg *config.Config, approver permissions.Approver) (*App, error) {
	ws, err := workspace.Open(cfg.Workspace, cfg.WorkspaceOpts.AllowCrossDevice)
	if err != nil {
		return nil, err
	}
	a := &App{Cfg: cfg, WS: ws, Approver: approver, Metrics: metrics.New()}
	a.Metrics.SetBudget(cfg.ContextBudget)

	idx, ierr := ctxpkg.Build(ws.Root, cfg.Exclude)
	if ierr != nil {
		a.IndexErr = ierr
	} else {
		a.Index = idx
		a.Context = ctxpkg.NewManager(idx, cfg.ContextBudget)
		a.Metrics.SetIndexDuration(idx.Duration)
	}
	if repo, ok := gitx.Detect(ws.Root); ok {
		a.Git = repo
	}

	a.Perm = permissions.NewEngine()
	a.Perm.SetAuto(cfg.AutoApprove)
	a.Perm.SetTrustReads(cfg.Permissions.TrustReads)
	a.Perm.SetAllowDestructive(cfg.Permissions.AllowDestructive)

	timeout, err := cfg.ShellTimeoutDuration()
	if err != nil {
		return nil, err
	}
	shell := &sandbox.Runner{
		Dir:     ws.Root,
		Timeout: timeout,
		Shell:   "bash",
		Docker: sandbox.DockerOptions{
			Enabled: cfg.Docker.Enabled,
			Image:   cfg.Docker.Image,
			Network: cfg.Docker.Network,
			Memory:  cfg.Docker.Memory,
			CPUs:    cfg.Docker.CPUs,
			Shell:   cfg.Docker.Shell,
		},
	}

	prov, err := BuildProvider(cfg, a.Metrics.AddRetry)
	if err != nil {
		return nil, err
	}
	a.Provider = prov
	a.Exec = &tools.Executor{
		WS:          ws,
		Perm:        a.Perm,
		Approver:    approver,
		Shell:       shell,
		Git:         a.Git,
		MaxOutput:   128 << 10,
		ToolTimeout: 2 * time.Minute,
		Exclude:     cfg.Exclude,
	}
	a.Agent = agent.New(prov, a.Exec, agent.ModeAgent, ws.Root)
	a.Agent.MaxSteps = cfg.MaxSteps
	a.Agent.Context = a.Context
	a.Agent.Metrics = a.Metrics

	store, err := sessions.Open(cfg.DBPath())
	if err != nil {
		return nil, fmt.Errorf("open session store: %w", err)
	}
	a.Store = store
	sess, err := store.Create(ctx, sessions.Session{
		Workspace: ws.Root,
		Provider:  cfg.Provider,
		Model:     cfg.Model,
		Status:    "active",
	})
	if err != nil {
		store.Close()
		return nil, err
	}
	a.Session = sess
	return a, nil
}

// BuildProvider constructs the OpenAI-compatible client for the config.
// onRetry, when set, is called for every retried request so retries can be
// counted in session metrics.
func BuildProvider(cfg *config.Config, onRetry func()) (provider.Provider, error) {
	key, _ := cfg.APIKey() // a missing key surfaces as a clear error on first request
	requireKey := cfg.Provider == "nvidia" || cfg.Provider == "openai" || cfg.Provider == "openrouter"
	reqTimeout, err := cfg.RequestTimeoutDuration()
	if err != nil {
		return nil, err
	}
	return openai.New(openai.Options{
		Name:       cfg.Provider,
		BaseURL:    cfg.BaseURL,
		APIKey:     key,
		KeyEnv:     cfg.APIKeyEnv,
		Model:      cfg.Model,
		RequireKey: requireKey,
		HTTP:       &http.Client{Timeout: reqTimeout},
		OnRetry:    onRetry,
	})
}

// Send runs one prompt through the agent and persists the new messages.
func (a *App) Send(ctx context.Context, prompt string, em func(agent.Event)) error {
	if a.Session != nil && a.Session.Title == "" {
		title := strings.TrimSpace(strings.Join(strings.Fields(prompt), " "))
		if len(title) > 60 {
			title = title[:60] + "…"
		}
		a.Session.Title = title
		_ = a.Store.Update(ctx, a.Session)
	}
	err := a.Agent.Run(ctx, prompt, em)
	a.persist(ctx)
	return err
}

// persist appends messages that have not been written yet and records usage.
func (a *App) persist(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Store == nil || a.Session == nil {
		return
	}
	hist := a.Agent.History()
	for _, m := range hist[a.saved:] {
		if err := a.Store.AppendMessage(ctx, a.Session.ID, m); err != nil {
			return
		}
	}
	a.saved = len(hist)
	snap := a.Metrics.Snapshot()
	in := snap.InputTokens - a.lastInput
	out := snap.OutputTokens - a.lastOutput
	if in > 0 || out > 0 {
		_ = a.Store.AddUsage(ctx, a.Session.ID, in, out)
		a.lastInput = snap.InputTokens
		a.lastOutput = snap.OutputTokens
	}
}

// Reset clears the conversation and starts a fresh persisted session.
func (a *App) Reset(ctx context.Context) error {
	a.Agent.Reset()
	a.mu.Lock()
	a.saved = 0
	a.mu.Unlock()
	sess, err := a.Store.Create(ctx, sessions.Session{
		Workspace: a.WS.Root,
		Provider:  a.Cfg.Provider,
		Model:     a.Cfg.Model,
		Status:    "active",
	})
	if err != nil {
		return err
	}
	a.Session = sess
	return nil
}

// Resume loads a stored session into the agent.
func (a *App) Resume(ctx context.Context, id string) ([]conv.Message, error) {
	sess, msgs, err := a.Store.Resume(ctx, id)
	if err != nil {
		return nil, err
	}
	a.Agent.LoadHistory(msgs)
	a.Session = sess
	a.mu.Lock()
	a.saved = len(msgs)
	a.mu.Unlock()
	return msgs, nil
}

// SetMode changes the agent mode.
func (a *App) SetMode(m agent.Mode) {
	a.Agent.SetMode(m)
	a.Perm.SetMode(permissions.Mode(m))
}

// SwitchModel changes the active model.
func (a *App) SwitchModel(model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return fmt.Errorf("model name is empty")
	}
	a.Cfg.Model = model
	a.Provider.SetModel(model)
	if a.Session != nil {
		a.Session.Model = model
		_ = a.Store.Update(context.Background(), a.Session)
	}
	return nil
}

// SwitchProvider rebuilds the provider client from a built-in preset.
func (a *App) SwitchProvider(name string) error {
	preset, ok := config.Presets[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return fmt.Errorf("unknown provider %q", name)
	}
	a.Cfg.Provider = strings.ToLower(strings.TrimSpace(name))
	a.Cfg.Model = preset.Model
	a.Cfg.BaseURL = preset.BaseURL
	a.Cfg.APIKeyEnv = preset.KeyEnv
	prov, err := BuildProvider(a.Cfg, a.Metrics.AddRetry)
	if err != nil {
		return err
	}
	a.Provider = prov
	a.Agent.Provider = prov
	if a.Session != nil {
		a.Session.Provider = a.Cfg.Provider
		a.Session.Model = a.Cfg.Model
		_ = a.Store.Update(context.Background(), a.Session)
	}
	return nil
}

// MapText renders the indexed workspace tree.
func (a *App) MapText() string {
	if a.Index == nil {
		if a.IndexErr != nil {
			return "workspace index unavailable: " + a.IndexErr.Error()
		}
		return "workspace index unavailable"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "workspace: %s\nfiles: %d  indexed bytes: %d  index time: %s\n",
		a.Index.Root, len(a.Index.Files), a.Index.TotalBytes, a.Index.Duration.Round(time.Millisecond))
	if len(a.Index.BuildSystems) > 0 {
		fmt.Fprintf(&b, "build: %s\n", strings.Join(a.Index.BuildSystems, ", "))
	}
	if len(a.Index.TestFrameworks) > 0 {
		fmt.Fprintf(&b, "tests: %s\n", strings.Join(a.Index.TestFrameworks, ", "))
	}
	b.WriteString("\n")
	b.WriteString(a.Index.Map(400))
	return b.String()
}

// ContextPreview shows the files the context manager would pack for a task.
func (a *App) ContextPreview(task string) string {
	if a.Context == nil {
		return "context manager unavailable"
	}
	if strings.TrimSpace(task) == "" {
		task = "project overview"
	}
	snips, used := a.Context.Pack(task, nil)
	if len(snips) == 0 {
		return "no relevant files found for: " + task
	}
	return ctxpkg.Render(snips, used)
}

// Stats renders a metrics summary.
func (a *App) Stats() string {
	s := a.Metrics.Snapshot()
	dur := time.Since(s.SessionStart).Round(time.Second)
	ctxPct := 0.0
	if s.ContextBudget > 0 {
		ctxPct = float64(s.ContextTokens) / float64(s.ContextBudget) * 100
	}
	return fmt.Sprintf(`session:      %s (%s)
model:        %s (%s)
tokens:       %d in / %d out
ttft:         %s
tokens/sec:   %.1f
context:      %d / %d tokens (%.0f%%)
tool time:    %s
retries:      %d
failures:     %d
index time:   %s
workspace:    %s
session id:   %s`,
		dur, s.SessionStart.Format(time.RFC3339), a.Cfg.Model, a.Cfg.Provider,
		s.InputTokens, s.OutputTokens, s.TTFT.Round(time.Millisecond), s.TokensPerSec,
		s.ContextTokens, s.ContextBudget, ctxPct, s.ToolTime.Round(time.Millisecond),
		s.Retries, s.Failures, s.IndexDuration.Round(time.Millisecond), a.WS.Root, a.sessionID())
}

func (a *App) sessionID() string {
	if a.Session == nil {
		return "-"
	}
	return a.Session.ID
}

// GitBranch returns the current branch or an empty string.
func (a *App) GitBranch(ctx context.Context) string {
	if a.Git == nil {
		return ""
	}
	b, err := a.Git.Branch(ctx)
	if err != nil {
		return ""
	}
	return b
}

// ChangedFiles returns the number of modified files.
func (a *App) ChangedFiles(ctx context.Context) int {
	if a.Git == nil {
		return 0
	}
	files, err := a.Git.ChangedFiles(ctx)
	if err != nil {
		return 0
	}
	return len(files)
}

// GitStatusText renders git status for the UI.
func (a *App) GitStatusText(ctx context.Context) string {
	if a.Git == nil {
		return "not a git repository"
	}
	branch, files, err := a.Git.Status(ctx)
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "branch: %s\n", branch)
	if len(files) == 0 {
		b.WriteString("working tree clean")
	}
	for _, f := range files {
		fmt.Fprintf(&b, "%s %s\n", f.Status, f.Path)
	}
	return b.String()
}

// GitDiff returns the uncommitted diff.
func (a *App) GitDiff(ctx context.Context) (string, error) {
	if a.Git == nil {
		return "", fmt.Errorf("not a git repository")
	}
	return a.Git.Diff(ctx, false)
}

// GitLog returns recent commits.
func (a *App) GitLog(ctx context.Context, limit int) (string, error) {
	if a.Git == nil {
		return "", fmt.Errorf("not a git repository")
	}
	return a.Git.Log(ctx, limit)
}

// GitStage stages paths, or everything when none are given.
func (a *App) GitStage(ctx context.Context, paths ...string) error {
	if a.Git == nil {
		return fmt.Errorf("not a git repository")
	}
	return a.Git.Stage(ctx, paths...)
}

// GitUnstage removes paths from the index.
func (a *App) GitUnstage(ctx context.Context, paths ...string) error {
	if a.Git == nil {
		return fmt.Errorf("not a git repository")
	}
	return a.Git.Unstage(ctx, paths...)
}

// GitSwitch checks out an existing branch.
func (a *App) GitSwitch(ctx context.Context, name string) error {
	if a.Git == nil {
		return fmt.Errorf("not a git repository")
	}
	return a.Git.Checkout(ctx, name)
}

// GitCreateBranch creates and checks out a branch.
func (a *App) GitCreateBranch(ctx context.Context, name string) error {
	if a.Git == nil {
		return fmt.Errorf("not a git repository")
	}
	return a.Git.CreateBranch(ctx, name)
}

// Commit stages all changes and commits.
func (a *App) Commit(ctx context.Context, message string) (string, error) {
	if a.Git == nil {
		return "", fmt.Errorf("not a git repository")
	}
	if err := a.Git.Stage(ctx); err != nil {
		return "", err
	}
	return a.Git.Commit(ctx, message)
}

// Checkpoint captures the working tree.
func (a *App) Checkpoint(ctx context.Context) (string, error) {
	if a.Git == nil {
		return "", fmt.Errorf("not a git repository")
	}
	return a.Git.Checkpoint(ctx)
}

// Checkpoints lists saved checkpoints.
func (a *App) Checkpoints(ctx context.Context) ([]string, error) {
	if a.Git == nil {
		return nil, fmt.Errorf("not a git repository")
	}
	return a.Git.ListCheckpoints(ctx)
}

// RestoreCheckpoint restores the working tree from a checkpoint. The caller is
// responsible for obtaining explicit user confirmation.
func (a *App) RestoreCheckpoint(ctx context.Context, id string) error {
	if a.Git == nil {
		return fmt.Errorf("not a git repository")
	}
	return a.Git.RestoreCheckpoint(ctx, id)
}

// Export writes the current session as Markdown or JSON and returns the path.
func (a *App) Export(ctx context.Context, format string) (string, error) {
	if a.Store == nil || a.Session == nil {
		return "", fmt.Errorf("no active session")
	}
	var data []byte
	ext := "md"
	switch format {
	case "json":
		b, err := a.Store.ExportJSON(ctx, a.Session.ID)
		if err != nil {
			return "", err
		}
		data, ext = b, "json"
	case "md", "markdown":
		s, err := a.Store.ExportMarkdown(ctx, a.Session.ID)
		if err != nil {
			return "", err
		}
		data = []byte(s)
	default:
		return "", fmt.Errorf("unknown export format %q", format)
	}
	dir := filepath.Join(a.Cfg.DataDir(), "exports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, a.Session.ID+"."+ext)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// Close persists final state and closes the database.
func (a *App) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	if a.Session != nil && a.Store != nil {
		a.Session.Status = "closed"
		_ = a.Store.Update(context.Background(), a.Session)
	}
	if a.Store != nil {
		return a.Store.Close()
	}
	return nil
}
