package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/recovery"
	"github.com/nimcode/nimcode/internal/verify"
)

// agentFixer adapts the main agent to verify.Fixer. It runs in agent mode and
// every tool call still passes through the permission engine.
type agentFixer struct {
	a       *App
	emit    func(agent.Event)
	onPaths func([]string)
}

func (f *agentFixer) Fix(ctx context.Context, req verify.FixRequest) (verify.FixResult, error) {
	if f.a.Agent == nil {
		return verify.FixResult{}, fmt.Errorf("no agent configured")
	}
	prev := f.a.Agent.GetMode()
	f.a.Agent.SetMode(agent.ModeAgent)
	defer f.a.Agent.SetMode(prev)

	var b strings.Builder
	b.WriteString("The project's tests failed. Fix the failures with focused changes.\n")
	if req.Task != "" {
		b.WriteString("Task context: " + req.Task + "\n")
	}
	fmt.Fprintf(&b, "Test command: %s\n", req.Command)
	if len(req.Responsible) > 0 {
		b.WriteString("Likely responsible files: " + strings.Join(req.Responsible, ", ") + "\n")
	}
	b.WriteString("\nFailures:\n")
	for _, fail := range req.Failures {
		loc := fail.File
		if fail.Line > 0 {
			loc = fmt.Sprintf("%s:%d", fail.File, fail.Line)
		}
		fmt.Fprintf(&b, "- %s %s %s\n", fail.Test, loc, strings.TrimSpace(fail.Message))
	}
	if len(req.Failures) == 0 {
		b.WriteString("- (the test command exited unsuccessfully; see output)\n")
	}
	output := req.Output
	if len(output) > 8000 {
		output = output[:8000] + "\n... (truncated)"
	}
	b.WriteString("\nTest output:\n```\n" + output + "\n```\n")
	b.WriteString("\nRules: do not delete or weaken tests; fix the cause. Rerun the relevant tests when practical.")

	var files []string
	err := f.a.Agent.Run(ctx, b.String(), func(ev agent.Event) {
		if ev.Kind == agent.EventToolEnd && ev.Outcome != nil {
			files = append(files, ev.Outcome.Result.Paths...)
			if f.onPaths != nil {
				f.onPaths(ev.Outcome.Result.Paths)
			}
		}
		if f.emit != nil {
			f.emit(ev)
		}
	})
	return verify.FixResult{Summary: "agent repair", ChangedFiles: files}, err
}

// Verify executes the project's tests and optionally repairs failures. It
// returns a report whose Success field is set only from an actual execution.
func (a *App) Verify(ctx context.Context, fix bool, task string, maxIterations int, em func(agent.Event)) (*verify.Report, error) {
	a.idxMu.RLock()
	idx := a.Index
	a.idxMu.RUnlock()

	var changed []string
	if a.Git != nil {
		changed, _ = a.Git.ChangedFiles(ctx)
	}

	var taskPtr *recovery.Task
	fixer := &agentFixer{
		a:    a,
		emit: em,
		onPaths: func(paths []string) {
			if taskPtr != nil {
				taskPtr.RecordAgentPaths(paths)
			}
		},
	}
	engine := &verify.Engine{
		Shell:         a.Exec.Shell,
		Index:         idx,
		Fixer:         fixer,
		MaxIterations: maxIterations,
	}
	if a.Recovery != nil {
		engine.BeforeFix = func(ctx context.Context) (func(bool), error) {
			task, err := a.Recovery.Begin(ctx)
			if err != nil {
				return func(bool) {}, nil
			}
			taskPtr = task
			return func(success bool) {
				if success {
					_, _ = task.Finish(true)
					return
				}
				plan, _ := task.Finish(false)
				a.recoveryMu.Lock()
				if plan != nil {
					a.lastTask = task
					a.lastPlan = plan
				}
				a.recoveryMu.Unlock()
			}, nil
		}
	}

	rep := engine.Verify(ctx, task, changed, fix, func(ev verify.Event) {
		if em == nil {
			return
		}
		switch ev.Kind {
		case "tests", "fix", "fixed", "failed":
			em(agent.Event{Kind: agent.EventNotice, Text: ev.Text})
		}
	})
	return &rep, nil
}
