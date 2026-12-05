package orchestra

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/agent"
)

// AgentRunner adapts the real NimCode agent to the Runner interface. Each
// stage gets a fresh conversation (controlled context), its own mode (and thus
// tool permissions), and a bounded step budget.
type AgentRunner struct {
	Agent *agent.Agent
}

// RunStage implements Runner.
func (r *AgentRunner) RunStage(ctx context.Context, req StageRequest, emit func(agent.Event)) (StageResult, error) {
	if r.Agent == nil {
		return StageResult{}, errors.New("no agent configured")
	}
	a := r.Agent
	a.SetMode(req.Stage.Mode)
	if req.Stage.MaxSteps > 0 {
		a.MaxSteps = req.Stage.MaxSteps
	}
	a.Reset()
	start := time.Now()
	var text strings.Builder
	var files []string
	toolCalls := 0
	err := a.Run(ctx, req.Stage.Prompt(req.Task, req.Prior), func(ev agent.Event) {
		switch ev.Kind {
		case agent.EventText:
			text.WriteString(ev.Text)
		case agent.EventToolStart:
			toolCalls++
		case agent.EventToolEnd:
			if ev.Outcome != nil {
				files = appendUnique(files, ev.Outcome.Result.Paths...)
			}
		}
		if emit != nil {
			emit(ev)
		}
	})
	return StageResult{Text: text.String(), ToolCalls: toolCalls, Files: files, Duration: time.Since(start)}, err
}

func appendUnique(list []string, values ...string) []string {
	for _, v := range values {
		found := false
		for _, x := range list {
			if x == v {
				found = true
				break
			}
		}
		if !found {
			list = append(list, v)
		}
	}
	return list
}
