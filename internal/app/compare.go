package app

import (
	"context"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/agent"
)

// CompareResult is one model's answer to the same prompt.
type CompareResult struct {
	Model     string
	Text      string
	Duration  time.Duration
	TTFT      time.Duration
	TokensIn  int
	TokensOut int
	ToolCalls int
	Err       error
}

// ComparisonModels returns the models to compare: the current model followed
// by configured models, deduplicated and capped.
func (a *App) ComparisonModels(limit int) []string {
	if limit <= 0 {
		limit = 3
	}
	if limit > 4 {
		limit = 4
	}
	seen := map[string]bool{}
	var out []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] || len(out) >= limit {
			return
		}
		seen[m] = true
		out = append(out, m)
	}
	add(a.Cfg.Model)
	for _, m := range a.Cfg.Models {
		add(m)
	}
	return out
}

// Compare runs the same prompt against each model sequentially in an isolated
// read-only context with tools disabled. The main conversation, mode, model,
// and tool settings are restored afterwards. Failures are recorded per model;
// no result is fabricated.
func (a *App) Compare(ctx context.Context, prompt string, models []string) []CompareResult {
	if strings.TrimSpace(prompt) == "" {
		return nil
	}
	if len(models) == 0 {
		models = a.ComparisonModels(3)
	}
	prevHist := a.Agent.History()
	prevMode := a.Agent.GetMode()
	prevModel := a.Provider.Model()
	prevDisable := a.Agent.DisableTools
	prevFormat := a.Agent.ResponseFormat
	defer func() {
		a.Agent.LoadHistory(prevHist)
		a.Agent.SetMode(prevMode)
		a.Provider.SetModel(prevModel)
		a.Agent.DisableTools = prevDisable
		a.Agent.ResponseFormat = prevFormat
	}()

	a.Agent.SetMode(agent.ModeAsk)
	a.Agent.DisableTools = true
	a.Agent.ResponseFormat = nil

	var results []CompareResult
	for _, model := range models {
		if ctx.Err() != nil {
			break
		}
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		a.Provider.SetModel(model)
		a.Agent.Reset()
		start := time.Now()
		r := CompareResult{Model: model}
		var text strings.Builder
		r.Err = a.Agent.Run(ctx, prompt, func(ev agent.Event) {
			switch ev.Kind {
			case agent.EventText:
				if r.TTFT == 0 {
					r.TTFT = time.Since(start)
				}
				text.WriteString(ev.Text)
			case agent.EventUsage:
				if ev.Usage != nil {
					r.TokensIn += ev.Usage.InputTokens
					r.TokensOut += ev.Usage.OutputTokens
				}
			case agent.EventToolStart:
				r.ToolCalls++
			}
		})
		r.Text = text.String()
		r.Duration = time.Since(start)
		results = append(results, r)
	}
	return results
}
