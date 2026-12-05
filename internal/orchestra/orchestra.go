// Package orchestra coordinates specialist agent stages.
//
// Orchestration is sequential: each stage runs to completion before the next
// begins, so two agents never modify the workspace at the same time. Stages
// have a role, a bounded step budget, a mode (and therefore tool permissions),
// a prompt built from prior outputs, and explicit completion criteria.
package orchestra

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/review"
)

// Role identifies a specialist.
type Role string

const (
	RoleArchitect Role = "architect"
	RoleDeveloper Role = "developer"
	RoleReviewer  Role = "reviewer"
	RoleTester    Role = "testing"
	RoleSecurity  Role = "security"
)

// Stage is one specialist step.
type Stage struct {
	Role     Role
	Title    string
	Mode     agent.Mode
	MaxSteps int
	// Provider and Model select the backend for this stage. Empty values use
	// the session defaults. FallbackModels are tried in order when a model
	// fails before producing any text or tool call.
	Provider       string
	Model          string
	FallbackModels []string
	// TokenBudget bounds input+output tokens for the stage (0 = unbounded).
	TokenBudget int
	// RequiresTools marks stages that need tool calling to do their job.
	RequiresTools bool
	// Structured requests provider-native JSON output when supported.
	Structured bool
	Prompt     func(task string, prior []Output) string
	Completion func(Output) error
}

// Output is the result of one stage.
type Output struct {
	Role      Role
	Text      string
	ToolCalls int
	Files     []string
	Duration  time.Duration
	Err       error
}

// StageRequest is handed to a Runner.
type StageRequest struct {
	Stage Stage
	Index int
	Total int
	Task  string
	Prior []Output
}

// StageResult is what a Runner returns.
type StageResult struct {
	Text         string
	ToolCalls    int
	Files        []string
	Duration     time.Duration
	Model        string
	InputTokens  int
	OutputTokens int
	Notes        []string
}

// Runner executes one stage. AgentRunner adapts the real agent; tests use a
// stub.
type Runner interface {
	RunStage(ctx context.Context, req StageRequest, emit func(agent.Event)) (StageResult, error)
}

// EventKind identifies orchestration updates.
type EventKind string

const (
	EventStageStart EventKind = "stage_start"
	EventAgent      EventKind = "agent"
	EventStageEnd   EventKind = "stage_end"
	EventError      EventKind = "error"
	EventDone       EventKind = "done"
)

// Event is one orchestration update.
type Event struct {
	Kind   EventKind
	Stage  Role
	Index  int
	Total  int
	Agent  *agent.Event
	Result *StageResult
	Err    error
}

// Conflict reports a file changed by more than one stage.
type Conflict struct {
	File   string
	Stages []string
}

// Report is the orchestration outcome.
type Report struct {
	Task      string
	Outputs   []Output
	Conflicts []Conflict
	Findings  []review.Finding
	Success   bool
	Err       error
	Duration  time.Duration
}

// Orchestrator runs stages in order.
type Orchestrator struct {
	Runner Runner
	Stages []Stage
}

// New builds an orchestrator with the default specialist pipeline.
func New(r Runner) *Orchestrator {
	return &Orchestrator{Runner: r, Stages: DefaultStages()}
}

// DefaultStages returns architect, developer, reviewer, testing, security.
func DefaultStages() []Stage {
	return []Stage{
		{
			Role: RoleArchitect, Title: "Plan", Mode: agent.ModePlan, MaxSteps: 4,
			Prompt: func(task string, prior []Output) string {
				return "As the architect, analyze this task and produce a concrete implementation plan.\n" +
					"Inspect the codebase as needed (read-only). Include: relevant files and how they interact, " +
					"step-by-step implementation, files expected to change, risks, and a verification plan.\n\nTask: " + task
			},
			Completion: func(o Output) error {
				if len(strings.TrimSpace(o.Text)) < 80 {
					return fmt.Errorf("architect plan is too short to act on")
				}
				return nil
			},
		},
		{
			Role: RoleDeveloper, Title: "Implement", Mode: agent.ModeAgent, MaxSteps: 14, RequiresTools: true,
			Prompt: func(task string, prior []Output) string {
				return "As the developer, implement the task using the architect's plan.\n" +
					"Make focused changes, then verify with the project's build or tests when practical.\n\n" +
					"Task: " + task + "\n\nArchitect plan:\n" + priorText(prior, RoleArchitect)
			},
		},
		{
			Role: RoleReviewer, Title: "Review", Mode: agent.ModeReview, MaxSteps: 6,
			Prompt: func(task string, prior []Output) string {
				return "As the reviewer, inspect the current uncommitted changes (git diff) for the task below.\n" +
					"Report bugs, security issues, logic errors, missing error handling, and missing tests, " +
					"each with severity and file:line references. Do not modify files.\n\nTask: " + task
			},
		},
		{
			Role: RoleTester, Title: "Verify", Mode: agent.ModeAgent, MaxSteps: 10, RequiresTools: true,
			Prompt: func(task string, prior []Output) string {
				return "As the testing specialist, run the project's tests and build for this workspace.\n" +
					"Fix only failures caused by the task. Report commands run and their outcomes.\n\nTask: " + task +
					"\n\nReview notes:\n" + priorText(prior, RoleReviewer)
			},
		},
		{
			Role: RoleSecurity, Title: "Security audit", Mode: agent.ModeAsk, MaxSteps: 6,
			Prompt: func(task string, prior []Output) string {
				return "As the security specialist, audit the changes for this task (read-only).\n" +
					"Focus on injection, path traversal, permission bypass, secret exposure, unsafe exec, and TLS.\n" +
					"Report severity and file:line references.\n\nTask: " + task
			},
		},
	}
}

func priorText(prior []Output, role Role) string {
	for _, o := range prior {
		if o.Role == role {
			if strings.TrimSpace(o.Text) == "" {
				return "(none)"
			}
			return o.Text
		}
	}
	return "(none)"
}

// Run executes all stages. It stops at the first stage error or unmet
// completion criterion.
func (o *Orchestrator) Run(ctx context.Context, task string, emit func(Event)) (Report, error) {
	start := time.Now()
	rep := Report{Task: task}
	send := func(ev Event) {
		if emit != nil {
			emit(ev)
		}
	}
	if strings.TrimSpace(task) == "" {
		rep.Err = fmt.Errorf("empty task")
		return rep, rep.Err
	}
	fileOwners := map[string][]string{}
	for i, st := range o.Stages {
		if err := ctx.Err(); err != nil {
			rep.Err = err
			send(Event{Kind: EventError, Stage: st.Role, Index: i + 1, Total: len(o.Stages), Err: err})
			return rep, err
		}
		send(Event{Kind: EventStageStart, Stage: st.Role, Index: i + 1, Total: len(o.Stages)})
		res, err := o.Runner.RunStage(ctx, StageRequest{
			Stage: st, Index: i + 1, Total: len(o.Stages), Task: task, Prior: append([]Output(nil), rep.Outputs...),
		}, func(ev agent.Event) {
			e := ev
			send(Event{Kind: EventAgent, Stage: st.Role, Index: i + 1, Total: len(o.Stages), Agent: &e})
		})
		out := Output{Role: st.Role, Text: res.Text, ToolCalls: res.ToolCalls, Files: res.Files, Duration: res.Duration, Err: err}
		rep.Outputs = append(rep.Outputs, out)
		for _, f := range res.Files {
			fileOwners[f] = appendOwner(fileOwners[f], string(st.Role))
		}
		if err != nil {
			rep.Err = fmt.Errorf("%s stage: %w", st.Role, err)
			send(Event{Kind: EventError, Stage: st.Role, Index: i + 1, Total: len(o.Stages), Err: rep.Err})
			return rep, rep.Err
		}
		if strings.TrimSpace(res.Text) == "" {
			rep.Err = fmt.Errorf("%s stage produced no output", st.Role)
			send(Event{Kind: EventError, Stage: st.Role, Index: i + 1, Total: len(o.Stages), Err: rep.Err})
			return rep, rep.Err
		}
		if st.Completion != nil {
			if err := st.Completion(out); err != nil {
				rep.Err = fmt.Errorf("%s stage: %w", st.Role, err)
				send(Event{Kind: EventError, Stage: st.Role, Index: i + 1, Total: len(o.Stages), Err: rep.Err})
				return rep, rep.Err
			}
		}
		send(Event{Kind: EventStageEnd, Stage: st.Role, Index: i + 1, Total: len(o.Stages), Result: &res})
	}
	rep.Conflicts = DetectConflicts(fileOwners)
	rep.Success = true
	rep.Duration = time.Since(start)
	send(Event{Kind: EventDone})
	return rep, nil
}

// DetectConflicts reports files owned by more than one stage. It is used
// before any parallel modification is allowed; the sequential pipeline still
// reports overlaps as coordination notes.
func DetectConflicts(owners map[string][]string) []Conflict {
	var out []Conflict
	for file, stages := range owners {
		if len(stages) > 1 {
			s := append([]string(nil), stages...)
			sort.Strings(s)
			out = append(out, Conflict{File: file, Stages: s})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

func appendOwner(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
