// Package provider defines the model backend used by the agent.
package provider

import (
	"context"

	"github.com/nimcode/nimcode/internal/conv"
)

// Usage is token accounting reported by a provider, when it reports any.
type Usage struct {
	InputTokens  int
	OutputTokens int
	TotalTokens  int
}

// ToolDef is an OpenAI-compatible function tool definition.
type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Request is one chat completion.
type Request struct {
	Model          string
	Messages       []conv.Message
	Tools          []ToolDef
	Temperature    float64
	ResponseFormat map[string]any
}

// ToolDelta is a partial tool call streamed by the model.
type ToolDelta struct {
	Index     int
	ID        string
	Name      string
	Arguments string
}

// Event is one streaming update.
type Event struct {
	Text       string
	Reasoning  string
	ToolDeltas []ToolDelta
	Usage      *Usage
	Finish     string
	Notice     string
}

// Stream yields events until completion. Recv returns io.EOF when the model
// finished cleanly. Any other error means the stream was interrupted and
// tool calls from that stream must not be executed.
type Stream interface {
	Recv() (Event, error)
	Close() error
}

// Capabilities describes what the adapter believes the endpoint supports.
type Capabilities struct {
	Streaming  bool
	Tools      bool
	Structured bool
}

// Provider talks to one model endpoint.
type Provider interface {
	Name() string
	Model() string
	SetModel(string)
	BaseURL() string
	Capabilities() Capabilities
	Chat(ctx context.Context, req Request) (Stream, error)
}
