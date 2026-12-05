package orchestra

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/provider"
)

type fakeStream struct {
	events []provider.Event
	err    error
	i      int
}

func (s *fakeStream) Recv() (provider.Event, error) {
	if s.i < len(s.events) {
		ev := s.events[s.i]
		s.i++
		return ev, nil
	}
	if s.err != nil {
		return provider.Event{}, s.err
	}
	return provider.Event{}, io.EOF
}
func (s *fakeStream) Close() error { return nil }

type fakeProvider struct {
	mu           sync.Mutex
	model        string
	caps         provider.Capabilities
	requests     []provider.Request
	failModels   map[string]bool
	failAfterTxt bool
	reply        string
	usage        *provider.Usage
}

func newFakeProvider() *fakeProvider {
	return &fakeProvider{
		model: "default-model",
		caps:  provider.Capabilities{Streaming: true, Tools: false, Structured: true},
		reply: "stage reply",
	}
}

func (p *fakeProvider) Name() string { return "fake" }
func (p *fakeProvider) Model() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.model
}
func (p *fakeProvider) SetModel(m string) {
	p.mu.Lock()
	p.model = m
	p.mu.Unlock()
}
func (p *fakeProvider) BaseURL() string                     { return "http://fake" }
func (p *fakeProvider) Capabilities() provider.Capabilities { return p.caps }
func (p *fakeProvider) Chat(_ context.Context, req provider.Request) (provider.Stream, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	model := p.model
	fail := p.failModels[model]
	p.mu.Unlock()
	if fail {
		return nil, errors.New("model unavailable")
	}
	events := []provider.Event{{Text: p.reply}}
	if p.usage != nil {
		events = append(events, provider.Event{Usage: p.usage})
	}
	var serr error
	if p.failAfterTxt {
		serr = io.ErrUnexpectedEOF
	}
	return &fakeStream{events: events, err: serr}, nil
}

func (p *fakeProvider) lastRequest() provider.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) == 0 {
		return provider.Request{}
	}
	return p.requests[len(p.requests)-1]
}

func testRunner(p *fakeProvider) *AgentRunner {
	a := agent.New(p, nil, agent.ModeAgent, ".")
	a.MaxSteps = 2
	return &AgentRunner{Agent: a}
}

func simpleStage() Stage {
	return Stage{
		Role:     RoleDeveloper,
		Mode:     agent.ModeAsk,
		MaxSteps: 2,
		Prompt:   func(task string, _ []Output) string { return task },
	}
}

func TestRunnerModelSelectionAndRestore(t *testing.T) {
	p := newFakeProvider()
	r := testRunner(p)
	st := simpleStage()
	st.Model = "stage-model"
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "do work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "stage-model" || res.Text != "stage reply" {
		t.Fatalf("result: %+v", res)
	}
	if got := p.Model(); got != "default-model" {
		t.Fatalf("model not restored: %s", got)
	}
	if req := p.lastRequest(); req.Model != "stage-model" {
		t.Fatalf("request model: %s", req.Model)
	}
}

func TestRunnerFallback(t *testing.T) {
	p := newFakeProvider()
	p.failModels = map[string]bool{"bad-model": true}
	r := testRunner(p)
	st := simpleStage()
	st.Model = "bad-model"
	st.FallbackModels = []string{"good-model"}
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Model != "good-model" {
		t.Fatalf("fallback not used: %+v", res)
	}
	found := false
	for _, n := range res.Notes {
		if strings.Contains(n, "bad-model") {
			found = true
		}
	}
	if !found {
		t.Fatalf("fallback not noted: %v", res.Notes)
	}
}

func TestRunnerNoFallbackAfterOutput(t *testing.T) {
	p := newFakeProvider()
	p.failAfterTxt = true
	p.failModels = map[string]bool{"good-model": true}
	r := testRunner(p)
	st := simpleStage()
	st.Model = "default-model"
	st.FallbackModels = []string{"good-model"}
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil)
	if err == nil {
		t.Fatal("expected the stream error")
	}
	if res.Model != "default-model" {
		t.Fatalf("fell back after partial output: %+v", res)
	}
	for _, n := range res.Notes {
		if strings.Contains(n, "failed before any output") {
			t.Fatalf("incorrectly treated as a pre-output failure: %v", res.Notes)
		}
	}
}

func TestRunnerTokenBudget(t *testing.T) {
	p := newFakeProvider()
	p.usage = &provider.Usage{InputTokens: 100, OutputTokens: 10, TotalTokens: 110}
	r := testRunner(p)
	st := simpleStage()
	st.TokenBudget = 10
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil)
	if err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("budget not enforced: %v", err)
	}
	if res.InputTokens != 100 || res.OutputTokens != 10 {
		t.Fatalf("usage not recorded: %+v", res)
	}
}

func TestRunnerCapabilityNotes(t *testing.T) {
	p := newFakeProvider()
	p.caps = provider.Capabilities{Streaming: true, Tools: false, Structured: false}
	r := testRunner(p)
	st := simpleStage()
	st.RequiresTools = true
	st.Structured = true
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Notes, " ")
	if !strings.Contains(joined, "tool calling") || !strings.Contains(joined, "structured output") {
		t.Fatalf("notes: %v", res.Notes)
	}
}

func TestRunnerStructuredOutputRequested(t *testing.T) {
	p := newFakeProvider()
	r := testRunner(p)
	st := simpleStage()
	st.Structured = true
	if _, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil); err != nil {
		t.Fatal(err)
	}
	if p.lastRequest().ResponseFormat == nil {
		t.Fatal("response format not requested")
	}
}

func TestRunnerProviderResolution(t *testing.T) {
	main := newFakeProvider()
	other := newFakeProvider()
	other.reply = "other provider reply"
	r := testRunner(main)
	r.Resolve = func(name string) (provider.Provider, error) {
		if name == "other" {
			return other, nil
		}
		return nil, errors.New("unknown")
	}
	st := simpleStage()
	st.Provider = "other"
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "other provider reply" {
		t.Fatalf("other provider not used: %+v", res)
	}
	if _, ok := r.Agent.Provider.(*fakeProvider); !ok || r.Agent.Provider != main {
		t.Fatal("agent provider was not restored")
	}
}

func TestRunnerBadProviderIsNoted(t *testing.T) {
	p := newFakeProvider()
	r := testRunner(p)
	r.Resolve = func(string) (provider.Provider, error) { return nil, errors.New("nope") }
	st := simpleStage()
	st.Provider = "missing"
	res, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range res.Notes {
		if strings.Contains(n, "unavailable") {
			found = true
		}
	}
	if !found {
		t.Fatalf("notes: %v", res.Notes)
	}
}

func TestRunnerStepBudgetApplied(t *testing.T) {
	p := newFakeProvider()
	r := testRunner(p)
	st := simpleStage()
	st.MaxSteps = 7
	if _, err := r.RunStage(context.Background(), StageRequest{Stage: st, Task: "work"}, nil); err != nil {
		t.Fatal(err)
	}
	if r.Agent.MaxSteps != 7 {
		t.Fatalf("step budget: %d", r.Agent.MaxSteps)
	}
}
