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
	"github.com/nimcode/nimcode/internal/collab"
	"github.com/nimcode/nimcode/internal/config"
	ctxpkg "github.com/nimcode/nimcode/internal/context"
	"github.com/nimcode/nimcode/internal/continuity"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/credentials"
	"github.com/nimcode/nimcode/internal/gitx"
	"github.com/nimcode/nimcode/internal/integration"
	"github.com/nimcode/nimcode/internal/memory"
	"github.com/nimcode/nimcode/internal/metrics"
	"github.com/nimcode/nimcode/internal/orchestra"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/plugins"
	"github.com/nimcode/nimcode/internal/project"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/provider/anthropic"
	"github.com/nimcode/nimcode/internal/provider/gemini"
	"github.com/nimcode/nimcode/internal/provider/openai"
	"github.com/nimcode/nimcode/internal/providers"
	"github.com/nimcode/nimcode/internal/recovery"
	"github.com/nimcode/nimcode/internal/review"
	"github.com/nimcode/nimcode/internal/sandbox"
	"github.com/nimcode/nimcode/internal/sessions"
	"github.com/nimcode/nimcode/internal/skills"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/workspace"
)

// App is one running NimCode session.
type App struct {
	Cfg         *config.Config
	Provider    provider.Provider
	WS          *workspace.Workspace
	Perm        *permissions.Engine
	Exec        *tools.Executor
	Agent       *agent.Agent
	Store       *sessions.Store
	Metrics     *metrics.Metrics
	Context     *ctxpkg.Manager
	Index       *ctxpkg.Index
	IndexErr    error
	Git         *gitx.Repo
	Session     *sessions.Session
	Approver    permissions.Approver
	LastNotice  string
	modelsMu    sync.Mutex
	modelsCache map[string]modelsEntry
	Recovery    *recovery.Engine
	Team        *orchestra.Orchestrator
	mcpServers  []mcpServer
	Memory      *memory.Store
	Skills      *skills.Set
	Plugins     *plugins.Set
	Integration *integration.Store
	Continuity  *continuity.Store
	Collab      *collab.Coordinator
	Providers   *providers.Registry
	Credentials credentials.SecretStore

	mu           sync.Mutex
	idxMu        sync.RWMutex
	recoveryMu   sync.Mutex
	lastTask     *recovery.Task
	lastPlan     *recovery.Plan
	activeSkill  string
	currentGroup string
	collabGroup  string
	saved        int
	lastInput    int
	lastOutput   int
	closed       bool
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

	idx, ierr := ctxpkg.BuildCached(ws.Root, cfg.Exclude, ctxpkg.CachePath(cfg.DataDir(), ws.Root))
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
	skillSet, _ := skills.Load([]string{
		filepath.Join(ws.Root, ".nimcode", "skills"),
		filepath.Join(cfg.DataDir(), "skills"),
	})
	a.Skills = skillSet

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

	vault, _, err := credentials.OpenPreferred(
		filepath.Join(cfg.DataDir(), "credentials.json"),
		filepath.Join(cfg.DataDir(), "credentials.key"),
		filepath.Join(cfg.DataDir(), "credentials.index"))
	if err != nil {
		return nil, fmt.Errorf("open credential vault: %w", err)
	}
	a.Credentials = vault
	a.Providers = providers.New()
	reqTimeout, terr := cfg.RequestTimeoutDuration()
	if terr != nil {
		return nil, terr
	}
	if err := a.registerProviderPreset(cfg.Provider, cfg.BaseURL, reqTimeout); err != nil {
		return nil, err
	}
	a.Metrics.SetCapacity(a.ModelContextWindow(cfg.Model))
	prov, err := BuildProvider(cfg, a.Metrics.AddRetry, a.keySource())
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
	if cfg.APIKeyEnv != "" {
		shell.ScrubEnv = []string{cfg.APIKeyEnv}
	}
	a.Agent = agent.New(prov, a.Exec, agent.ModeAgent, ws.Root)
	if text, name, err := project.Load(ws.Root); err == nil && text != "" {
		a.Agent.ProjectInstructions = "Project instructions (" + name + "):\n" + text
	}
	a.Agent.MaxSteps = cfg.MaxSteps
	a.Agent.MaxStalledSteps = cfg.MaxStalledSteps
	a.Agent.HistoryBudget = cfg.HistoryBudget
	a.Agent.Context = a.Context
	a.Agent.Metrics = a.Metrics
	a.Recovery = recovery.New(ws, cfg.DataDir(), a.Git, cfg.Exclude)
	team := orchestra.New(&orchestra.AgentRunner{Agent: a.Agent, Resolve: a.resolveProvider})
	applyStageConfig(team.Stages, cfg.Team.Models)
	a.Team = team
	if cfg.Plugins.Enabled {
		set, _ := plugins.Load(filepath.Join(ws.Root, ".nimcode", "plugins"))
		a.Plugins = set
		a.Exec.Extra = append(a.Exec.Extra, set.Tools([]string{cfg.APIKeyEnv}, 30*time.Second, ws.Root)...)
	}
	a.startMCPServers(ctx)

	var store *sessions.Store
	if cfg.Session.Encrypt {
		keyPath := cfg.Session.KeyFile
		if keyPath == "" {
			keyPath = filepath.Join(cfg.DataDir(), "session.key")
		}
		store, err = sessions.OpenEncrypted(cfg.DBPath(), keyPath)
	} else {
		store, err = sessions.Open(cfg.DBPath())
	}
	if err != nil {
		return nil, fmt.Errorf("open session store: %w", err)
	}
	a.Store = store
	mem, err := memory.Open(filepath.Join(cfg.DataDir(), "memory.db"))
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("open project memory: %w", err)
	}
	a.Memory = mem
	integ, err := integration.Open(cfg.DBPath())
	if err != nil {
		mem.Close()
		store.Close()
		return nil, fmt.Errorf("open integration store: %w", err)
	}
	a.Integration = integ
	cont, err := continuity.Open(cfg.DBPath())
	if err != nil {
		integ.Close()
		mem.Close()
		store.Close()
		return nil, fmt.Errorf("open continuity store: %w", err)
	}
	a.Continuity = cont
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

// resolveProvider returns a client for a provider preset. The session provider
// is returned as-is; other presets get their own client so a stage can use a
// different endpoint without disturbing the session.
func (a *App) resolveProvider(name string) (provider.Provider, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == a.Cfg.Provider {
		return a.Provider, nil
	}
	preset, ok := config.Presets[name]
	if !ok {
		return nil, fmt.Errorf("unknown provider preset %q", name)
	}
	key := os.Getenv(preset.KeyEnv)
	reqTimeout, err := a.Cfg.RequestTimeoutDuration()
	if err != nil {
		return nil, err
	}
	if name == "gemini" {
		return gemini.New(gemini.Options{
			Name: "gemini", BaseURL: preset.BaseURL, APIKey: key, KeyEnv: preset.KeyEnv,
			Model: "", RequireKey: true, HTTP: &http.Client{Timeout: reqTimeout}, OnRetry: a.Metrics.AddRetry,
		})
	}
	if name == "anthropic" {
		// The stage supplies the model before the request is sent.
		return anthropic.New(anthropic.Options{
			Name: "anthropic", BaseURL: preset.BaseURL, APIKey: key, KeyEnv: preset.KeyEnv,
			Model: "", RequireKey: true, HTTP: &http.Client{Timeout: reqTimeout},
			OnRetry: a.Metrics.AddRetry,
		})
	}
	return openai.New(openai.Options{
		Name:       name,
		BaseURL:    preset.BaseURL,
		APIKey:     key,
		KeyEnv:     preset.KeyEnv,
		Model:      preset.Model,
		RequireKey: name != "ollama",
		HTTP:       &http.Client{Timeout: reqTimeout},
		OnRetry:    a.Metrics.AddRetry,
	})
}

// applyStageConfig overlays per-role model, fallback, budget, and capability
// settings onto the default specialist stages.
func applyStageConfig(stages []orchestra.Stage, models map[string]config.StageConfig) {
	for i := range stages {
		sc, ok := models[string(stages[i].Role)]
		if !ok {
			continue
		}
		if sc.Provider != "" {
			stages[i].Provider = sc.Provider
		}
		if sc.Model != "" {
			stages[i].Model = sc.Model
		}
		if len(sc.FallbackModels) > 0 {
			stages[i].FallbackModels = sc.FallbackModels
		}
		if sc.MaxSteps > 0 {
			stages[i].MaxSteps = sc.MaxSteps
		}
		stages[i].TokenBudget = sc.TokenBudget
		stages[i].Structured = sc.Structured
	}
}

// BuildProvider constructs the OpenAI-compatible client for the config.
// onRetry, when set, is called for every retried request so retries can be
// counted in session metrics.
func BuildProvider(cfg *config.Config, onRetry func(), keySource func() (string, error)) (provider.Provider, error) {
	key, _ := cfg.APIKey() // a missing key surfaces as a clear error on first request
	requireKey := cfg.Provider == "nvidia" || cfg.Provider == "openai" || cfg.Provider == "openrouter"
	reqTimeout, err := cfg.RequestTimeoutDuration()
	if err != nil {
		return nil, err
	}
	if cfg.Provider == "gemini" {
		return gemini.New(gemini.Options{
			Name: "gemini", BaseURL: cfg.BaseURL, APIKey: key, KeyEnv: cfg.APIKeyEnv,
			Model: cfg.Model, RequireKey: true, HTTP: &http.Client{Timeout: reqTimeout}, OnRetry: onRetry,
		})
	}
	if cfg.Provider == "anthropic" {
		return anthropic.New(anthropic.Options{
			Name: "anthropic", BaseURL: cfg.BaseURL, APIKey: key, KeyEnv: cfg.APIKeyEnv,
			Model: cfg.Model, RequireKey: true, HTTP: &http.Client{Timeout: reqTimeout},
			OnRetry: onRetry,
		})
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
		KeySource:  keySource,
	})
}

// Send runs one prompt through the agent and persists the new messages.
// In agent mode a task checkpoint is taken first, so a failed task can be
// inspected and recovered with RecoverLast.
func (a *App) Send(ctx context.Context, prompt string, em func(agent.Event)) error {
	if a.Session != nil && a.Session.Title == "" {
		title := strings.TrimSpace(strings.Join(strings.Fields(prompt), " "))
		if len(title) > 60 {
			title = title[:60] + "…"
		}
		a.Session.Title = title
		_ = a.Store.Update(ctx, a.Session)
	}
	var task *recovery.Task
	if a.Recovery != nil && a.Agent.GetMode() == agent.ModeAgent {
		task, _ = a.Recovery.Begin(ctx) // best effort: a task without a checkpoint still runs
	}
	a.injectMemory(ctx)
	wrapped := em
	if task != nil {
		wrapped = func(ev agent.Event) {
			if ev.Kind == agent.EventToolEnd && ev.Outcome != nil {
				task.RecordAgentPaths(ev.Outcome.Result.Paths)
			}
			if em != nil {
				em(ev)
			}
		}
	}
	runPrompt := prompt
	if skillPrompt := a.takeSkillPrompt(); skillPrompt != "" {
		runPrompt = skillPrompt + "\n\nUser request:\n" + prompt
	}
	if peerContext := a.integrationContext(ctx); peerContext != "" {
		runPrompt = peerContext + "\n\n" + runPrompt
	}
	a.saveCheckpoint(ctx, prompt, "Running", "await the model response", continuity.TrustAgentProposed, em)
	err := a.Agent.Run(ctx, runPrompt, wrapped)
	finalState, finalNext := "Completed", "review the result"
	if err != nil {
		finalState, finalNext = "Failed", "inspect the failure; use /recover or retry"
	}
	a.saveCheckpoint(ctx, prompt, finalState, finalNext, continuity.TrustAgentProposed, em)
	if task != nil {
		if err != nil {
			plan, perr := task.Finish(false)
			a.recoveryMu.Lock()
			if perr == nil && plan != nil && (len(plan.Restorable)+len(plan.Conflicts)+len(plan.Unattributed)) > 0 {
				a.lastTask = task
				a.lastPlan = plan
			} else {
				_ = task.Discard()
				a.lastTask = nil
				a.lastPlan = nil
			}
			a.recoveryMu.Unlock()
		} else {
			_, _ = task.Finish(true)
		}
	}
	a.persist(ctx)
	if err == nil {
		a.proposeTaskMemory(ctx, prompt)
	}
	return err
}

// ActivateSkill applies a skill to the next request.
func (a *App) ActivateSkill(name string) error {
	if a.Skills == nil {
		return fmt.Errorf("skills are unavailable")
	}
	sk, ok := a.Skills.Get(name)
	if !ok {
		return fmt.Errorf("unknown skill %q", name)
	}
	a.mu.Lock()
	a.activeSkill = sk.Name
	a.mu.Unlock()
	return nil
}

// ClearSkill removes a pending skill.
func (a *App) ClearSkill() {
	a.mu.Lock()
	a.activeSkill = ""
	a.mu.Unlock()
}

// ActiveSkill returns the skill waiting to be applied.
func (a *App) ActiveSkill() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.activeSkill
}

func (a *App) takeSkillPrompt() string {
	a.mu.Lock()
	name := a.activeSkill
	a.activeSkill = ""
	a.mu.Unlock()
	if name == "" || a.Skills == nil {
		return ""
	}
	p, _ := a.Skills.Prompt(name)
	return p
}

// InitProjectFile creates NIMCODE.md and loads it into the agent.
func (a *App) InitProjectFile() (string, error) {
	p, err := project.WriteTemplate(a.WS.Root)
	if err != nil {
		return "", err
	}
	if text, name, err := project.Load(a.WS.Root); err == nil && text != "" {
		a.Agent.ProjectInstructions = "Project instructions (" + name + "):\n" + text
	}
	return p, nil
}

// injectMemory loads human-confirmed project memory into the agent prompt.
func (a *App) injectMemory(ctx context.Context) {
	if a.Memory == nil || a.Agent == nil {
		return
	}
	if text, err := a.Memory.ContextText(ctx, 2000); err == nil {
		a.Agent.ProjectMemory = text
	}
}

// proposeTaskMemory records a model-generated task summary as an untrusted
// proposal. It never enters context until a human confirms it.
func (a *App) proposeTaskMemory(ctx context.Context, prompt string) {
	if a.Memory == nil || a.Session == nil {
		return
	}
	hist := a.Agent.History()
	last := ""
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Role == conv.RoleAssistant && strings.TrimSpace(hist[i].Content) != "" {
			last = hist[i].Content
			break
		}
	}
	if last == "" {
		return
	}
	if len(last) > 500 {
		last = last[:500] + "…"
	}
	p := prompt
	if len(p) > 200 {
		p = p[:200] + "…"
	}
	content := "Task: " + p + "\nOutcome: " + last
	_, _ = a.Memory.ProposeFromModel(ctx, memory.KindTaskSummary, content, "agent", "session:"+a.Session.ID, 0.35)
}

// RunTeam executes the specialist pipeline, forwarding agent events. Stage
// boundaries and conflicts are delivered as notices so any consumer of agent
// events can display them.
func (a *App) RunTeam(ctx context.Context, task string, em func(agent.Event)) error {
	if a.Team == nil {
		return fmt.Errorf("team orchestration is not configured")
	}
	a.injectMemory(ctx)
	emit := func(ev agent.Event) {
		if em != nil {
			em(ev)
		}
	}
	rep, err := a.Team.Run(ctx, task, func(ev orchestra.Event) {
		switch ev.Kind {
		case orchestra.EventStageStart:
			emit(agent.Event{Kind: agent.EventNotice, Text: fmt.Sprintf("◆ %s (%d/%d)", ev.Stage, ev.Index, ev.Total)})
		case orchestra.EventAgent:
			if ev.Agent != nil {
				emit(*ev.Agent)
			}
		case orchestra.EventStageEnd:
			d := time.Duration(0)
			if ev.Result != nil {
				d = ev.Result.Duration
			}
			emit(agent.Event{Kind: agent.EventNotice, Text: fmt.Sprintf("✓ %s %s", ev.Stage, d.Round(time.Millisecond))})
		case orchestra.EventError:
			if ev.Err != nil {
				emit(agent.Event{Kind: agent.EventError, Err: ev.Err})
			}
		}
	})
	if len(rep.Conflicts) > 0 {
		var parts []string
		for _, c := range rep.Conflicts {
			parts = append(parts, fmt.Sprintf("%s (%s)", c.File, strings.Join(c.Stages, ", ")))
		}
		emit(agent.Event{Kind: agent.EventNotice, Text: "coordination: overlapping files: " + strings.Join(parts, "; ")})
	}
	// Keep a resumable summary in the session.
	var summary strings.Builder
	summary.WriteString("[team run] " + task)
	for _, o := range rep.Outputs {
		text := strings.TrimSpace(o.Text)
		if len(text) > 1500 {
			text = text[:1500] + "…"
		}
		fmt.Fprintf(&summary, "\n\n## %s\n%s", o.Role, text)
	}
	a.Agent.AppendHistory([]conv.Message{{Role: conv.RoleAssistant, Content: summary.String()}})
	a.persist(ctx)
	state := agent.StateDone
	if err != nil {
		state = agent.StateFailed
	}
	emit(agent.Event{Kind: agent.EventDone, State: state, Err: err})
	return err
}

// RecoveryPlan returns the plan for the most recent failed task, if any.
// When the in-memory task is gone it falls back to the newest checkpoint on
// disk, so recovery survives a restart.
func (a *App) RecoveryPlan() *recovery.Plan {
	a.recoveryMu.Lock()
	defer a.recoveryMu.Unlock()
	if a.lastPlan != nil {
		p := *a.lastPlan
		return &p
	}
	if a.Recovery == nil {
		return nil
	}
	ids, err := a.Recovery.List()
	if err != nil || len(ids) == 0 {
		return nil
	}
	task, err := a.Recovery.Load(ids[0])
	if err != nil {
		return nil
	}
	plan, err := task.Plan()
	if err != nil {
		return nil
	}
	a.lastTask = task
	a.lastPlan = &plan
	return &plan
}

// RecoverLast restores the files attributable to the last failed task that
// have not been changed since. Conflicts are returned and left untouched.
func (a *App) RecoverLast(ctx context.Context) (recovered, conflicts []string, err error) {
	a.recoveryMu.Lock()
	task := a.lastTask
	a.recoveryMu.Unlock()
	if task == nil {
		if a.RecoveryPlan() == nil {
			return nil, nil, fmt.Errorf("no failed task to recover")
		}
		a.recoveryMu.Lock()
		task = a.lastTask
		a.recoveryMu.Unlock()
	}
	recovered, conflicts, err = task.Recover(ctx)
	a.recoveryMu.Lock()
	if err == nil && len(conflicts) == 0 {
		a.lastTask = nil
		a.lastPlan = nil
	} else if err == nil {
		if plan, perr := task.Plan(); perr == nil {
			a.lastPlan = &plan
		}
	}
	a.recoveryMu.Unlock()
	return recovered, conflicts, err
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
	// Build against a candidate config first; only apply it when valid.
	candidate := *a.Cfg
	candidate.Provider = strings.ToLower(strings.TrimSpace(name))
	candidate.Model = preset.Model
	candidate.BaseURL = preset.BaseURL
	candidate.APIKeyEnv = preset.KeyEnv
	reqTimeout, terr := candidate.RequestTimeoutDuration()
	if terr != nil {
		return terr
	}
	prov, err := BuildProvider(&candidate, a.Metrics.AddRetry, a.keySource())
	if err != nil {
		return err
	}
	a.Cfg.Provider = candidate.Provider
	a.Cfg.Model = candidate.Model
	a.Cfg.BaseURL = candidate.BaseURL
	a.Cfg.APIKeyEnv = candidate.APIKeyEnv
	if err := a.registerProviderPreset(a.Cfg.Provider, a.Cfg.BaseURL, reqTimeout); err != nil {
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
	a.idxMu.RLock()
	idx, idxErr := a.Index, a.IndexErr
	a.idxMu.RUnlock()
	if idx == nil {
		if idxErr != nil {
			return "workspace index unavailable: " + idxErr.Error()
		}
		return "workspace index unavailable"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "workspace: %s\nfiles: %d  indexed bytes: %d  index time: %s\n",
		idx.Root, len(idx.Files), idx.TotalBytes, idx.Duration.Round(time.Millisecond))
	if len(idx.BuildSystems) > 0 {
		fmt.Fprintf(&b, "build: %s\n", strings.Join(idx.BuildSystems, ", "))
	}
	if len(idx.TestFrameworks) > 0 {
		fmt.Fprintf(&b, "tests: %s\n", strings.Join(idx.TestFrameworks, ", "))
	}
	b.WriteString("\n")
	b.WriteString(idx.Map(400))
	return b.String()
}

// IndexStats reports the number of indexed files, for the UI.
func (a *App) IndexStats() (files int, ok bool) {
	a.idxMu.RLock()
	defer a.idxMu.RUnlock()
	if a.Index == nil {
		return 0, false
	}
	return len(a.Index.Files), true
}

// RefreshIndex re-indexes the workspace incrementally (unchanged files come
// from the on-disk cache). It is called after a task that may have changed
// files.
func (a *App) RefreshIndex() error {
	a.idxMu.Lock()
	defer a.idxMu.Unlock()
	if a.WS == nil {
		return fmt.Errorf("workspace is not configured")
	}
	idx, err := ctxpkg.BuildCached(a.WS.Root, a.Cfg.Exclude, ctxpkg.CachePath(a.Cfg.DataDir(), a.WS.Root))
	if err != nil {
		return err
	}
	a.Index = idx
	a.IndexErr = nil
	a.Context = ctxpkg.NewManager(idx, a.Cfg.ContextBudget)
	a.Agent.Context = a.Context
	a.Metrics.SetIndexDuration(idx.Duration)
	return nil
}

// ContextPreview shows the files the context manager would pack for a task.
func (a *App) ContextPreview(task string) string {
	a.idxMu.RLock()
	mgr := a.Context
	a.idxMu.RUnlock()
	if mgr == nil {
		return "context manager unavailable"
	}
	if strings.TrimSpace(task) == "" {
		task = "project overview"
	}
	snips, used := mgr.Pack(task, nil)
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

// Review analyzes the current uncommitted changes. Deterministic rules always
// run; when useModel is set and reviewer_model is configured, a model review
// pass adds findings that are validated against the real files.
func (a *App) Review(ctx context.Context, useModel bool) (review.Report, error) {
	if a.Git == nil {
		return review.Report{}, fmt.Errorf("not a git repository")
	}
	patch, err := a.Git.Diff(ctx, false)
	if err != nil {
		return review.Report{}, err
	}
	if strings.TrimSpace(patch) == "" {
		return review.Report{}, fmt.Errorf("no changes to review")
	}
	rep := review.AnalyzeDiff(patch)
	if !useModel || strings.TrimSpace(a.Cfg.ReviewerModel) == "" {
		return rep, nil
	}
	contents := map[string]string{}
	files, _ := a.Git.ChangedFiles(ctx)
	for _, rel := range files {
		abs, err := a.WS.Resolve(rel)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil || len(data) > 1<<20 || bytesIndexByte(data, 0) >= 0 {
			continue
		}
		contents[filepath.ToSlash(rel)] = string(data)
	}
	prev := a.Provider.Model()
	a.Provider.SetModel(a.Cfg.ReviewerModel)
	defer a.Provider.SetModel(prev)
	lr := &review.LLMReviewer{Provider: a.Provider}
	if a.Provider.Capabilities().Structured {
		lr.ResponseFormat = map[string]any{"type": "json_object"}
	}
	findings, rejected, rerr := lr.Review(ctx, patch, contents)
	if rerr != nil {
		return rep, fmt.Errorf("model review: %w", rerr)
	}
	return review.Combine(rep, findings, rejected), nil
}

func bytesIndexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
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
	a.closeMCPServers()
	if a.Integration != nil && a.Session != nil {
		_, _ = a.Integration.ReleaseAll(context.Background(), a.Session.ID)
	}
	if a.Session != nil && a.Store != nil {
		a.Session.Status = "closed"
		_ = a.Store.Update(context.Background(), a.Session)
	}
	if a.Store != nil {
		err := a.Store.Close()
		if a.Integration != nil {
			_ = a.Integration.Close()
		}
		if a.Continuity != nil {
			_ = a.Continuity.Close()
		}
		if a.Memory != nil {
			_ = a.Memory.Close()
		}
		return err
	}
	if a.Memory != nil {
		return a.Memory.Close()
	}
	return nil
}

// registerProviderPreset adds a provider and its environment key once.
func (a *App) registerProviderPreset(id, endpoint string, timeout time.Duration) error {
	if _, ok := a.Providers.Get(id); ok {
		return nil
	}
	if err := a.Providers.Register(providers.Provider{
		ID: id, Name: id, Type: "openai-compatible", Endpoint: endpoint, Timeout: timeout,
	}); err != nil {
		return err
	}
	if a.Cfg.APIKeyEnv != "" {
		if err := a.Providers.AddKey(id, providers.KeyProfile{
			ID: "env", Name: a.Cfg.APIKeyEnv, CredentialRef: "env:" + a.Cfg.APIKeyEnv, Priority: 100,
		}); err != nil {
			return err
		}
	}
	return nil
}

// keySource selects a key for each request and resolves its credential.
func (a *App) keySource() func() (string, error) {
	return func() (string, error) {
		k, err := a.Providers.SelectKey(a.Cfg.Provider, providers.StrategyPriority, "", time.Now())
		if err != nil {
			// Local endpoints (custom, Ollama) may legitimately need no key.
			if a.Cfg.Provider == "custom" || a.Cfg.Provider == "ollama" {
				return "", nil
			}
			return "", err
		}
		if strings.HasPrefix(k.CredentialRef, "env:") {
			name := strings.TrimPrefix(k.CredentialRef, "env:")
			v := os.Getenv(name)
			if v == "" {
				return "", fmt.Errorf("API key is not set; export %s", name)
			}
			return v, nil
		}
		return a.Credentials.Get(k.CredentialRef)
	}
}

// RegisterModel adds a model to the session configuration and provider
// registry. It is in-memory unless the user also updates the config file.
func (a *App) RegisterModel(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("model name is empty")
	}
	for _, x := range a.Cfg.Models {
		if x == name {
			return fmt.Errorf("model %q is already registered", name)
		}
	}
	a.Cfg.Models = append(a.Cfg.Models, name)
	if a.Providers != nil {
		if err := a.Providers.AddModel(a.Cfg.Provider, providers.Model{ID: name, Enabled: true}); err != nil && !strings.Contains(err.Error(), "already exists") {
			return err
		}
	}
	return nil
}
