// Package agent orchestrates the model/tool loop.
//
// One Run performs up to MaxSteps model turns. Each turn streams the model
// response, accumulates any tool calls, executes them through the tool layer
// (which enforces permissions), feeds structured results back, and continues.
// Tool calls from an interrupted stream are never executed.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	ctxpkg "github.com/nimcode/nimcode/internal/context"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/metrics"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/tools"
)

// Mode selects how autonomous the agent is.
type Mode string

const (
	ModeAgent  Mode = "agent"
	ModePlan   Mode = "plan"
	ModeAsk    Mode = "ask"
	ModeReview Mode = "review"
)

// State is the high-level agent phase, shown in the UI.
type State string

const (
	StateIdle      State = "idle"
	StateContext   State = "gathering context"
	StatePlanning  State = "planning"
	StateReasoning State = "reasoning"
	StateExecuting State = "executing tools"
	StateVerifying State = "verifying"
	StateDone      State = "done"
	StateFailed    State = "failed"
	StateCancelled State = "cancelled"
)

// EventKind identifies an emitted update.
type EventKind string

const (
	EventText      EventKind = "text"
	EventReasoning EventKind = "reasoning"
	EventNotice    EventKind = "notice"
	EventToolStart EventKind = "tool_start"
	EventToolEnd   EventKind = "tool_end"
	EventUsage     EventKind = "usage"
	EventState     EventKind = "state"
	EventError     EventKind = "error"
	EventDone      EventKind = "done"
)

// Event is one update from a Run.
type Event struct {
	Kind    EventKind
	Text    string
	Call    *tools.Call
	Outcome *tools.Outcome
	Usage   *provider.Usage
	State   State
	Err     error
}

// Agent owns a conversation and drives the tool loop.
type Agent struct {
	Provider provider.Provider
	Exec     *tools.Executor
	MaxSteps int
	// MaxStalledSteps stops an unlimited run that makes no progress.
	// 0 disables the protection.
	MaxStalledSteps int
	Mode            Mode
	Workdir         string
	Context         *ctxpkg.Manager
	ContextBudget   int
	Metrics         *metrics.Metrics
	// SystemExtra is appended to the system prompt, used by orchestrated
	// specialist stages.
	SystemExtra string
	// ProjectMemory is human-confirmed project knowledge appended to the
	// system prompt.
	ProjectMemory string
	// ProjectInstructions is workspace guidance from NIMCODE.md or AGENTS.md.
	ProjectInstructions string
	// HistoryBudget is an approximate token budget for conversation history.
	// Zero disables automatic compaction.
	HistoryBudget int
	// Last request context breakdown (estimated tokens).
	SystemTokens  int
	ToolTokens    int
	HistoryTokens int
	SnippetTokens int
	// ResponseFormat requests provider-native structured output when the
	// endpoint supports it. The client downgrades gracefully if it does not.
	ResponseFormat map[string]any
	// DisableTools forces a text-only turn, used for model comparison.
	DisableTools bool

	mu      sync.Mutex
	history []conv.Message
}

// New builds an agent.
func New(p provider.Provider, exec *tools.Executor, mode Mode, workdir string) *Agent {
	if mode == "" {
		mode = ModeAgent
	}
	return &Agent{Provider: p, Exec: exec, Mode: mode, Workdir: workdir, MaxSteps: 20}
}

// SetMode changes the operating mode.
func (a *Agent) SetMode(m Mode) {
	a.mu.Lock()
	a.Mode = m
	a.mu.Unlock()
}

// GetMode returns the current mode.
func (a *Agent) GetMode() Mode {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.Mode
}

// History returns a copy of the conversation.
func (a *Agent) History() []conv.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]conv.Message, len(a.history))
	copy(out, a.history)
	return out
}

// Reset clears the conversation.
func (a *Agent) Reset() {
	a.mu.Lock()
	a.history = nil
	a.mu.Unlock()
}

// LoadHistory replaces the conversation, for example when resuming a session.
func (a *Agent) LoadHistory(msgs []conv.Message) {
	a.mu.Lock()
	a.history = append([]conv.Message(nil), msgs...)
	a.mu.Unlock()
}

// AppendHistory adds messages to the conversation.
func (a *Agent) AppendHistory(msgs []conv.Message) {
	a.mu.Lock()
	a.history = append(a.history, msgs...)
	a.mu.Unlock()
}

// Compact trims the conversation to approximately the last keep messages while
// preserving the most recent user turn. A summary marker records the cut.
func (a *Agent) Compact(keep int) int {
	if keep < 2 {
		keep = 2
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.history) <= keep {
		return 0
	}
	cut := len(a.history) - keep
	// Do not start with an orphan tool result.
	for cut < len(a.history) && a.history[cut].Role == conv.RoleTool {
		cut++
	}
	dropped := cut
	kept := append([]conv.Message(nil), a.history[cut:]...)
	a.history = append([]conv.Message{{
		Role:    conv.RoleUser,
		Content: fmt.Sprintf("[earlier conversation compacted: %d messages omitted]", dropped),
	}}, kept...)
	return dropped
}

// autoCompact trims history when its approximate token size exceeds
// HistoryBudget. It never leaves an orphan tool result at the start of the
// kept conversation.
func (a *Agent) autoCompact() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.HistoryBudget <= 0 || len(a.history) < 4 {
		return 0
	}
	total := estimateMessages(a.history)
	if total <= a.HistoryBudget {
		return 0
	}
	target := a.HistoryBudget * 3 / 4
	kept := 0
	cut := len(a.history)
	for cut > 0 {
		m := a.history[cut-1]
		kept += estimateMessage(m)
		cut--
		if kept >= target && m.Role == conv.RoleUser {
			break
		}
	}
	for cut < len(a.history) && a.history[cut].Role != conv.RoleUser {
		cut++
	}
	if cut <= 0 || cut >= len(a.history) {
		return 0
	}
	dropped := cut
	rest := append([]conv.Message(nil), a.history[cut:]...)
	a.history = append([]conv.Message{{
		Role:    conv.RoleUser,
		Content: fmt.Sprintf("[earlier conversation compacted automatically: %d messages omitted]", dropped),
	}}, rest...)
	return dropped
}

func estimateMessages(msgs []conv.Message) int {
	n := 0
	for _, m := range msgs {
		n += estimateMessage(m)
	}
	return n
}

func estimateMessage(m conv.Message) int {
	n := len(m.Content)/4 + 4
	for _, tc := range m.ToolCalls {
		n += (len(tc.Name) + len(tc.Arguments)) / 4
	}
	return n
}

func (a *Agent) append(m conv.Message) {
	m.CreatedAt = time.Now().UTC()
	a.mu.Lock()
	a.history = append(a.history, m)
	a.mu.Unlock()
}

func (a *Agent) snapshot() []conv.Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]conv.Message, len(a.history))
	copy(out, a.history)
	return out
}

func emit(em func(Event), ev Event) {
	if em != nil {
		em(ev)
	}
}

func emitState(em func(Event), st State) {
	emit(em, Event{Kind: EventState, State: st})
}

// Run processes one user prompt to completion. Events are delivered
// synchronously on the calling goroutine.
func (a *Agent) Run(ctx context.Context, prompt string, em func(Event)) error {
	if strings.TrimSpace(prompt) == "" {
		return errors.New("empty prompt")
	}
	maxSteps := a.MaxSteps
	unlimited := maxSteps <= 0
	a.append(conv.Message{Role: conv.RoleUser, Content: prompt})

	if n := a.autoCompact(); n > 0 {
		emit(em, Event{Kind: EventNotice, Text: fmt.Sprintf("compacted %d older messages to fit the history budget", n)})
	}

	var snippets []ctxpkg.Snippet
	if a.Context != nil {
		emitState(em, StateContext)
		snippets, _ = a.Context.Pack(prompt, pinnedPaths(prompt, a.Context.Index))
	}

	seenCalls := map[string]bool{}
	sigCount := map[string]int{}
	stalled := 0
	for step := 0; unlimited || step < maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			emitState(em, StateCancelled)
			emit(em, Event{Kind: EventDone, State: StateCancelled, Err: err})
			return err
		}
		emitState(em, StateReasoning)
		msgs := append([]conv.Message{{Role: conv.RoleSystem, Content: a.systemPrompt(snippets)}}, a.snapshot()...)
		req := provider.Request{Model: a.Provider.Model(), Messages: msgs, Temperature: 0.2, ResponseFormat: a.ResponseFormat}
		if a.Provider.Capabilities().Tools && !a.DisableTools {
			req.Tools = a.definitions()
		}
		a.SystemTokens = estimateMessage(msgs[0])
		a.HistoryTokens = estimateMessages(msgs[1:])
		a.ToolTokens = estimateTools(req.Tools)
		a.SnippetTokens = 0
		for _, sn := range snippets {
			a.SnippetTokens += sn.Tokens
		}
		if a.Metrics != nil {
			a.Metrics.SetContextTokens(a.SystemTokens + a.ToolTokens + a.HistoryTokens + a.SnippetTokens)
		}
		start := time.Now()
		stream, err := a.Provider.Chat(ctx, req)
		if err != nil {
			if a.Metrics != nil {
				a.Metrics.AddFailure()
			}
			state := StateFailed
			if ctx.Err() != nil {
				state = StateCancelled
			}
			emitState(em, state)
			emit(em, Event{Kind: EventError, Err: err, State: state})
			emit(em, Event{Kind: EventDone, State: state, Err: err})
			return err
		}
		text, calls, usage, err := a.consume(ctx, stream, em)
		latency := time.Since(start)
		if usage != nil && a.Metrics != nil {
			a.Metrics.ObserveRequest(usage.InputTokens, usage.OutputTokens, latency, 0)
		}
		if err != nil {
			// Interrupted stream: discard any accumulated tool calls.
			if ctx.Err() != nil {
				emitState(em, StateCancelled)
				emit(em, Event{Kind: EventDone, State: StateCancelled, Err: ctx.Err()})
				return ctx.Err()
			}
			if a.Metrics != nil {
				a.Metrics.AddFailure()
			}
			emitState(em, StateFailed)
			emit(em, Event{Kind: EventError, Err: err, State: StateFailed})
			emit(em, Event{Kind: EventDone, State: StateFailed, Err: err})
			return err
		}
		if text != "" || len(calls) > 0 {
			a.append(conv.Message{Role: conv.RoleAssistant, Content: text, ToolCalls: calls})
		}
		if len(calls) == 0 {
			emitState(em, StateDone)
			emit(em, Event{Kind: EventDone, State: StateDone})
			return nil
		}
		emitState(em, StateExecuting)
		progressed := strings.TrimSpace(text) != ""
		for _, tc := range calls {
			if err := ctx.Err(); err != nil {
				emitState(em, StateCancelled)
				emit(em, Event{Kind: EventDone, State: StateCancelled, Err: err})
				return err
			}
			c := tools.Call{ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments}
			if c.ID == "" {
				c.ID = fmt.Sprintf("call_%d_%d", step, len(seenCalls))
			}
			key := c.ID + "\x00" + c.Name + "\x00" + c.Arguments
			cc := c
			emit(em, Event{Kind: EventToolStart, Call: &cc})
			var out tools.Outcome
			sig := c.Name + "\x00" + c.Arguments
			if seenCalls[key] || sigCount[sig] >= 2 {
				out = tools.Outcome{Call: cc, Err: errors.New("duplicate tool call ignored (repeated identical call blocked)")}
			} else {
				seenCalls[key] = true
				sigCount[sig]++
				out = a.Exec.Execute(ctx, cc)
				if out.Err == nil {
					progressed = true
				}
			}
			if a.Metrics != nil {
				a.Metrics.AddToolTime(out.Result.Duration)
			}
			a.append(conv.Message{
				Role:       conv.RoleTool,
				Name:       cc.Name,
				ToolCallID: cc.ID,
				Content:    toolContent(out),
			})
			o := out
			emit(em, Event{Kind: EventToolEnd, Outcome: &o})
			if ctx.Err() != nil {
				emitState(em, StateCancelled)
				emit(em, Event{Kind: EventDone, State: StateCancelled, Err: ctx.Err()})
				return ctx.Err()
			}
		}
		if !progressed {
			stalled++
			if a.MaxStalledSteps > 0 && stalled >= a.MaxStalledSteps {
				err := fmt.Errorf("no progress after %d consecutive step(s); stopping (max_stalled_steps=%d)", stalled, a.MaxStalledSteps)
				emitState(em, StateFailed)
				emit(em, Event{Kind: EventError, Err: err, State: StateFailed})
				emit(em, Event{Kind: EventDone, State: StateFailed, Err: err})
				return err
			}
		} else {
			stalled = 0
		}
	}
	err := fmt.Errorf("agent step limit reached (%d steps)", maxSteps)
	emitState(em, StateFailed)
	emit(em, Event{Kind: EventError, Err: err, State: StateFailed})
	emit(em, Event{Kind: EventDone, State: StateFailed, Err: err})
	return err
}

func (a *Agent) definitions() []provider.ToolDef {
	all := a.Exec.Definitions()
	mode := a.GetMode()
	if mode == ModeAgent {
		return all
	}
	var out []provider.ToolDef
	for _, d := range all {
		if a.Exec.ClassOf(d.Name) == permissions.ClassRead {
			out = append(out, d)
		}
	}
	return out
}

func toolContent(o tools.Outcome) string {
	if o.Err != nil {
		prefix := "ERROR"
		var denied *tools.DeniedError
		if errors.As(o.Err, &denied) {
			prefix = "DENIED"
		}
		body := o.Result.Content()
		if body == "" {
			return prefix + ": " + o.Err.Error()
		}
		return prefix + ": " + o.Err.Error() + "\n" + body
	}
	return o.Result.Content()
}

// consume drains a stream. Tool calls are returned only when the stream ended
// cleanly.
func (a *Agent) consume(ctx context.Context, stream provider.Stream, em func(Event)) (string, []conv.ToolCall, *provider.Usage, error) {
	defer stream.Close()
	var text strings.Builder
	var usage *provider.Usage
	acc := newToolAccumulator()
	first := time.Now()
	sawToken := false
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return text.String(), nil, usage, err
		}
		if ctx.Err() != nil {
			return text.String(), nil, usage, ctx.Err()
		}
		if ev.Notice != "" {
			emit(em, Event{Kind: EventNotice, Text: ev.Notice})
		}
		if ev.Text != "" {
			if !sawToken {
				sawToken = true
				if a.Metrics != nil {
					a.Metrics.ObserveTTFT(time.Since(first))
				}
			}
			text.WriteString(ev.Text)
			emit(em, Event{Kind: EventText, Text: ev.Text})
		}
		if ev.Reasoning != "" {
			emit(em, Event{Kind: EventReasoning, Text: ev.Reasoning})
		}
		for _, d := range ev.ToolDeltas {
			acc.add(d)
		}
		if ev.Usage != nil {
			// Providers may repeat cumulative usage in every chunk; keep only
			// the final object and emit it once after the stream ends.
			usage = ev.Usage
		}
	}
	if usage != nil {
		emit(em, Event{Kind: EventUsage, Usage: usage})
	}
	return text.String(), acc.calls(), usage, nil
}

type toolAccumulator struct {
	order []int
	by    map[int]*provider.ToolDelta
}

func newToolAccumulator() *toolAccumulator {
	return &toolAccumulator{by: map[int]*provider.ToolDelta{}}
}

func (t *toolAccumulator) add(d provider.ToolDelta) {
	cur, ok := t.by[d.Index]
	if !ok {
		cur = &provider.ToolDelta{Index: d.Index}
		t.by[d.Index] = cur
		t.order = append(t.order, d.Index)
	}
	if d.ID != "" {
		cur.ID = d.ID
	}
	cur.Name += d.Name
	cur.Arguments += d.Arguments
}

func (t *toolAccumulator) calls() []conv.ToolCall {
	var out []conv.ToolCall
	for _, idx := range t.order {
		d := t.by[idx]
		if strings.TrimSpace(d.Name) == "" {
			continue
		}
		out = append(out, conv.ToolCall{ID: d.ID, Name: d.Name, Arguments: d.Arguments})
	}
	return out
}

func (a *Agent) systemPrompt(snippets []ctxpkg.Snippet) string {
	var b strings.Builder
	b.WriteString("You are NimCode, an AI coding agent running in the user's terminal.\n")
	b.WriteString("You work directly in a software workspace using tools. Be precise and honest.\n")
	if a.Workdir != "" {
		fmt.Fprintf(&b, "Workspace root: %s\n", a.Workdir)
	}
	b.WriteString(`
NimCode app help (use this when the user asks how to do something in NimCode):
- Add a model or API key: in the TUI run /model and choose "+ Add model". Keys are stored in the OS keyring or an encrypted credentials file, never in config.yaml.
- Switch or list models: /model <name>, /model list (interactive picker).
- Sessions: /sessions, /session new|switch|rename|close|status; alt+n creates, alt+s opens the switcher.
- Integrate another session's work: /integrate <session> [--mode context|shared|worktree].
- Never ask the user to paste an API key into chat or into a config file.

Rules:
- Inspect files before changing them. Prefer read_file and search_files over guessing.
- Use edit_file with old_text that occurs exactly once; use write_file for new files.
- After changes, verify with tests or the build when practical.
- Never claim a tool succeeded unless its result says so. Report failures plainly.
- Keep responses concise and use Markdown.
`)
	switch a.GetMode() {
	case ModePlan:
		b.WriteString(`
MODE: PLAN (read-only). Do not modify files or run state-changing commands.
Inspect the code as needed, then produce a structured plan:
1. Goal and constraints
2. Relevant files and how they interact
3. Step-by-step implementation
4. Files expected to change
5. Risks and edge cases
6. Verification plan
End by asking the user to approve implementation.
`)
	case ModeAsk:
		b.WriteString("\nMODE: ASK (read-only). Answer questions and explain the codebase. Do not modify anything.\n")
	case ModeReview:
		b.WriteString(`
MODE: REVIEW (read-only). Analyze the current changes for bugs, security issues,
logic errors, performance problems, maintainability, missing tests, and regressions.
Report findings grouped by severity (critical/high/medium/low) with file:line references.
`)
	default:
		b.WriteString("\nMODE: AGENT. You may inspect, edit, execute, and verify within the permission policy.\n")
	}
	if len(snippets) > 0 {
		b.WriteString("\nRelevant workspace context (auto-selected, may be truncated):\n")
		b.WriteString(ctxpkg.PromptBlock(snippets))
	}
	if strings.TrimSpace(a.SystemExtra) != "" {
		b.WriteString("\n")
		b.WriteString(a.SystemExtra)
		b.WriteString("\n")
	}
	if strings.TrimSpace(a.ProjectInstructions) != "" {
		b.WriteString("\n")
		b.WriteString(a.ProjectInstructions)
		b.WriteString("\n")
	}
	if strings.TrimSpace(a.ProjectMemory) != "" {
		b.WriteString("\n")
		b.WriteString(a.ProjectMemory)
		b.WriteString("\n")
	}
	return b.String()
}

func estimateTools(defs []provider.ToolDef) int {
	n := 0
	for _, d := range defs {
		n += len(d.Name+d.Description)/4 + 4
		if d.Parameters != nil {
			if raw, err := json.Marshal(d.Parameters); err == nil {
				n += len(raw) / 4
			}
		}
	}
	return n
}

var pathLike = regexp.MustCompile(`[A-Za-z0-9_./-]+\.[A-Za-z0-9_]+`)

func pinnedPaths(prompt string, idx *ctxpkg.Index) []string {
	if idx == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range pathLike.FindAllString(prompt, 20) {
		m = strings.TrimPrefix(m, "./")
		if seen[m] {
			continue
		}
		if _, ok := idx.Find(m); ok {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}
