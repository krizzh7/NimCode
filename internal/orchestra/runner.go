package orchestra

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/provider"
)

// AgentRunner adapts the real NimCode agent to the Runner interface. Each
// stage gets a fresh conversation (controlled context), its own mode (and thus
// tool permissions), a model with optional fallbacks, and a bounded step and
// token budget.
type AgentRunner struct {
	Agent *agent.Agent
	// Resolve builds a provider client for a named provider preset. When nil,
	// only the session provider is used.
	Resolve func(providerName string) (provider.Provider, error)
}

// RunStage implements Runner.
func (r *AgentRunner) RunStage(ctx context.Context, req StageRequest, emit func(agent.Event)) (StageResult, error) {
	if r.Agent == nil {
		return StageResult{}, errors.New("no agent configured")
	}
	a := r.Agent
	if a.Provider == nil {
		return StageResult{}, errors.New("agent has no provider")
	}
	res := StageResult{}
	prevProvider := a.Provider
	prevModel := a.Provider.Model()
	prevFormat := a.ResponseFormat
	prevExtra := a.SystemExtra
	defer func() {
		a.Provider = prevProvider
		prevProvider.SetModel(prevModel)
		a.ResponseFormat = prevFormat
		a.SystemExtra = prevExtra
	}()

	a.SetMode(req.Stage.Mode)
	if req.Stage.MaxSteps > 0 {
		a.MaxSteps = req.Stage.MaxSteps
	}
	a.Reset()

	if req.Stage.Provider != "" && r.Resolve != nil {
		if p, err := r.Resolve(req.Stage.Provider); err == nil && p != nil {
			a.Provider = p
		} else {
			res.Notes = append(res.Notes, fmt.Sprintf("provider %q unavailable (%v); using %s", req.Stage.Provider, err, prevProvider.Name()))
		}
	}

	caps := a.Provider.Capabilities()
	if req.Stage.Structured {
		if caps.Structured {
			a.ResponseFormat = map[string]any{"type": "json_object"}
		} else {
			res.Notes = append(res.Notes, "structured output unsupported by this provider; using plain text")
		}
	}
	if req.Stage.RequiresTools && !caps.Tools {
		res.Notes = append(res.Notes, "provider does not support tool calling; stage runs without tools")
	}

	models := append([]string{req.Stage.Model}, req.Stage.FallbackModels...)
	if strings.TrimSpace(models[0]) == "" {
		models[0] = a.Provider.Model()
	}
	base := a.History()
	var lastErr error
	for i, model := range models {
		if strings.TrimSpace(model) == "" {
			continue
		}
		if i > 0 {
			a.LoadHistory(base)
		}
		a.Provider.SetModel(model)
		res.Model = model
		text, calls, in, out, err := r.runOnce(ctx, req, emit)
		res.Text, res.ToolCalls = text, calls
		res.InputTokens += in
		res.OutputTokens += out
		if err == nil {
			return res, nil
		}
		lastErr = err
		// Never retry on another model after side effects or partial output.
		if calls > 0 || strings.TrimSpace(text) != "" {
			return res, err
		}
		res.Notes = append(res.Notes, fmt.Sprintf("model %s failed before any output: %v", model, err))
	}
	if lastErr == nil {
		lastErr = errors.New("no model configured for stage")
	}
	return res, lastErr
}

func (r *AgentRunner) runOnce(ctx context.Context, req StageRequest, emit func(agent.Event)) (text string, toolCalls, inputTokens, outputTokens int, err error) {
	runCtx := ctx
	cancel := func() {}
	if req.Stage.TokenBudget > 0 {
		runCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	exceeded := false
	var b strings.Builder
	err = r.Agent.Run(runCtx, req.Stage.Prompt(req.Task, req.Prior), func(ev agent.Event) {
		switch ev.Kind {
		case agent.EventText:
			b.WriteString(ev.Text)
		case agent.EventToolStart:
			toolCalls++
		case agent.EventUsage:
			if ev.Usage != nil {
				inputTokens += ev.Usage.InputTokens
				outputTokens += ev.Usage.OutputTokens
				if req.Stage.TokenBudget > 0 && inputTokens+outputTokens > req.Stage.TokenBudget && !exceeded {
					exceeded = true
					cancel()
				}
			}
		}
		if emit != nil {
			emit(ev)
		}
	})
	if exceeded {
		return b.String(), toolCalls, inputTokens, outputTokens, fmt.Errorf("stage token budget %d exceeded", req.Stage.TokenBudget)
	}
	return b.String(), toolCalls, inputTokens, outputTokens, err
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
