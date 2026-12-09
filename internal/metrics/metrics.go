// Package metrics records runtime measurements for a NimCode session.
package metrics

import (
	"sync"
	"time"
)

// Snapshot is a point-in-time copy of session measurements.
type Snapshot struct {
	TTFT            time.Duration
	Latency         time.Duration
	TokensPerSec    float64
	InputTokens     int
	OutputTokens    int
	ToolTime        time.Duration
	Retries         int
	Failures        int
	ContextTokens   int
	ContextBudget   int
	ContextCapacity int
	SessionStart    time.Time
	IndexDuration   time.Duration
	LastRequestAt   time.Time
}

// Metrics accumulates session measurements. It is safe for concurrent use.
type Metrics struct {
	mu   sync.Mutex
	snap Snapshot
}

// New returns metrics anchored at the current time.
func New() *Metrics {
	return &Metrics{snap: Snapshot{SessionStart: time.Now()}}
}

// SetBudget records the context token budget.
func (m *Metrics) SetBudget(n int) {
	m.mu.Lock()
	m.snap.ContextBudget = n
	m.mu.Unlock()
}

// SetCapacity records the selected model's context window when known.
func (m *Metrics) SetCapacity(n int) {
	m.mu.Lock()
	m.snap.ContextCapacity = n
	m.mu.Unlock()
}

// SetContextTokens records how much context was packed for the latest request.
func (m *Metrics) SetContextTokens(n int) {
	m.mu.Lock()
	m.snap.ContextTokens = n
	m.mu.Unlock()
}

// SetIndexDuration records workspace indexing time.
func (m *Metrics) SetIndexDuration(d time.Duration) {
	m.mu.Lock()
	m.snap.IndexDuration = d
	m.mu.Unlock()
}

// ObserveTTFT records time to first token for the latest request.
func (m *Metrics) ObserveTTFT(d time.Duration) {
	m.mu.Lock()
	m.snap.TTFT = d
	m.mu.Unlock()
}

// ObserveRequest records token usage and total latency for one completion.
func (m *Metrics) ObserveRequest(input, output int, latency, ttft time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.InputTokens += input
	m.snap.OutputTokens += output
	m.snap.Latency = latency
	if ttft > 0 {
		m.snap.TTFT = ttft
	}
	gen := latency - ttft
	if gen < time.Millisecond {
		gen = latency
	}
	if output > 0 && gen > 0 {
		m.snap.TokensPerSec = float64(output) / gen.Seconds()
	}
	m.snap.LastRequestAt = time.Now()
}

// AddToolTime adds a tool execution duration.
func (m *Metrics) AddToolTime(d time.Duration) {
	m.mu.Lock()
	m.snap.ToolTime += d
	m.mu.Unlock()
}

// AddRetry increments the retry counter.
func (m *Metrics) AddRetry() {
	m.mu.Lock()
	m.snap.Retries++
	m.mu.Unlock()
}

// AddFailure increments the failure counter.
func (m *Metrics) AddFailure() {
	m.mu.Lock()
	m.snap.Failures++
	m.mu.Unlock()
}

// Snapshot returns a copy of the current measurements.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap
}
