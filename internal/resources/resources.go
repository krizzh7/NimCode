// Package resources tracks token, request, latency, and cost usage with
// explicit limits.
//
// Cost is computed only from pricing the caller configured or the provider
// reported. If no pricing is known, usage is returned without a cost rather
// than an invented one.
package resources

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Pricing is micro-USD per one million tokens.
type Pricing struct {
	InputPerMillion  int64
	OutputPerMillion int64
}

// Budget is a hard limit. Zero means unlimited.
type Budget struct {
	MaxInputTokens  int
	MaxOutputTokens int
	MaxRequests     int
	MaxConcurrent   int
	MaxCostMicros   int64
}

// Usage is an accounting record.
type Usage struct {
	Provider     string
	Model        string
	KeyID        string
	SessionID    string
	InputTokens  int
	OutputTokens int
	Requests     int
	Retries      int
	Errors       int
	Latency      time.Duration
	CostMicros   int64
}

func (u *Usage) add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.Requests += o.Requests
	u.Retries += o.Retries
	u.Errors += o.Errors
	u.Latency += o.Latency
	u.CostMicros += o.CostMicros
	if o.Provider != "" {
		u.Provider = o.Provider
	}
	if o.Model != "" {
		u.Model = o.Model
	}
	if o.KeyID != "" {
		u.KeyID = o.KeyID
	}
	if o.SessionID != "" {
		u.SessionID = o.SessionID
	}
}

// Tracker aggregates usage per scope and enforces a budget.
type Tracker struct {
	mu      sync.Mutex
	budget  Budget
	pricing map[string]Pricing
	totals  map[string]*Usage
	active  int
}

// New creates a tracker.
func New(b Budget) *Tracker {
	return &Tracker{budget: b, pricing: map[string]Pricing{}, totals: map[string]*Usage{}}
}

// SetPricing records model pricing metadata. It is never guessed.
func (t *Tracker) SetPricing(model string, p Pricing) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pricing[model] = p
}

// TryAcquire reserves a concurrency slot.
func (t *Tracker) TryAcquire() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.budget.MaxConcurrent > 0 && t.active >= t.budget.MaxConcurrent {
		return fmt.Errorf("concurrency limit %d reached", t.budget.MaxConcurrent)
	}
	t.active++
	return nil
}

// Release frees a concurrency slot.
func (t *Tracker) Release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active > 0 {
		t.active--
	}
}

// Active returns the number of held slots.
func (t *Tracker) Active() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active
}

// Record adds usage to a scope, computes cost when pricing is known, and
// returns any budget violations. The usage is stored even when a limit is
// exceeded so the overage is visible.
func (t *Tracker) Record(scope string, u Usage) (cost int64, costKnown bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	cur := t.totals[scope]
	if cur == nil {
		cur = &Usage{}
		t.totals[scope] = cur
	}
	if u.Requests == 0 {
		u.Requests = 1
	}
	if p, ok := t.pricing[u.Model]; ok {
		cost = int64(u.InputTokens)*p.InputPerMillion/1_000_000 + int64(u.OutputTokens)*p.OutputPerMillion/1_000_000
		u.CostMicros += cost
		costKnown = true
	}
	cur.add(u)
	return cost, costKnown, t.checkLocked()
}

func (t *Tracker) totalLocked() Usage {
	var total Usage
	for _, u := range t.totals {
		total.add(*u)
	}
	return total
}

func (t *Tracker) checkLocked() error {
	total := t.totalLocked()
	var problems []string
	if t.budget.MaxInputTokens > 0 && total.InputTokens > t.budget.MaxInputTokens {
		problems = append(problems, fmt.Sprintf("input tokens %d exceed %d", total.InputTokens, t.budget.MaxInputTokens))
	}
	if t.budget.MaxOutputTokens > 0 && total.OutputTokens > t.budget.MaxOutputTokens {
		problems = append(problems, fmt.Sprintf("output tokens %d exceed %d", total.OutputTokens, t.budget.MaxOutputTokens))
	}
	if t.budget.MaxRequests > 0 && total.Requests > t.budget.MaxRequests {
		problems = append(problems, fmt.Sprintf("requests %d exceed %d", total.Requests, t.budget.MaxRequests))
	}
	if t.budget.MaxCostMicros > 0 && total.CostMicros > t.budget.MaxCostMicros {
		problems = append(problems, fmt.Sprintf("cost %d micro-USD exceeds %d", total.CostMicros, t.budget.MaxCostMicros))
	}
	if len(problems) > 0 {
		return fmt.Errorf("budget exceeded: %s", strings.Join(problems, "; "))
	}
	return nil
}

// Snapshot returns a scope's usage.
func (t *Tracker) Snapshot(scope string) Usage {
	t.mu.Lock()
	defer t.mu.Unlock()
	if u := t.totals[scope]; u != nil {
		return *u
	}
	return Usage{}
}

// Total returns aggregate usage across scopes.
func (t *Tracker) Total() Usage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.totalLocked()
}

// Remaining returns the budget headroom; -1 means unlimited.
func (t *Tracker) Remaining() Budget {
	t.mu.Lock()
	defer t.mu.Unlock()
	total := t.totalLocked()
	rem := func(limit, used int) int {
		if limit <= 0 {
			return -1
		}
		if limit-used < 0 {
			return 0
		}
		return limit - used
	}
	out := Budget{
		MaxInputTokens:  rem(t.budget.MaxInputTokens, total.InputTokens),
		MaxOutputTokens: rem(t.budget.MaxOutputTokens, total.OutputTokens),
		MaxRequests:     rem(t.budget.MaxRequests, total.Requests),
		MaxConcurrent:   rem(t.budget.MaxConcurrent, t.active),
	}
	if t.budget.MaxCostMicros > 0 {
		out.MaxCostMicros = t.budget.MaxCostMicros - total.CostMicros
		if out.MaxCostMicros < 0 {
			out.MaxCostMicros = 0
		}
	} else {
		out.MaxCostMicros = -1
	}
	return out
}

// Scopes lists recorded scopes sorted.
func (t *Tracker) Scopes() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.totals))
	for s := range t.totals {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
