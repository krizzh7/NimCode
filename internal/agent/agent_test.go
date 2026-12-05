package agent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/sandbox"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/workspace"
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
	mu      sync.Mutex
	scripts [][]provider.Event
	errs    []error
	reqs    []provider.Request
	caps    provider.Capabilities
}

func newFake(scripts ...[]provider.Event) *fakeProvider {
	return &fakeProvider{scripts: scripts, caps: provider.Capabilities{Streaming: true, Tools: true}}
}

func (p *fakeProvider) Name() string                        { return "fake" }
func (p *fakeProvider) Model() string                       { return "fake-model" }
func (p *fakeProvider) SetModel(string)                     {}
func (p *fakeProvider) BaseURL() string                     { return "http://fake" }
func (p *fakeProvider) Capabilities() provider.Capabilities { return p.caps }
func (p *fakeProvider) Chat(_ context.Context, req provider.Request) (provider.Stream, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, req)
	i := len(p.reqs) - 1
	if i >= len(p.scripts) {
		return nil, errors.New("no scripted response")
	}
	var err error
	if i < len(p.errs) {
		err = p.errs[i]
	}
	return &fakeStream{events: p.scripts[i], err: err}, nil
}
func (p *fakeProvider) requests() []provider.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]provider.Request(nil), p.reqs...)
}

func text(s string) provider.Event { return provider.Event{Text: s} }

func td(index int, id, name, args string) provider.Event {
	return provider.Event{ToolDeltas: []provider.ToolDelta{{Index: index, ID: id, Name: name, Arguments: args}}}
}

func testAgent(t *testing.T, p provider.Provider, perm *permissions.Engine, approver permissions.Approver) (*Agent, *tools.Executor, string) {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	ex := &tools.Executor{
		WS:          ws,
		Perm:        perm,
		Approver:    approver,
		Shell:       &sandbox.Runner{Dir: ws.Root, Timeout: 5 * time.Second, MaxBytes: 64 << 10},
		MaxOutput:   1 << 20,
		ToolTimeout: 10 * time.Second,
	}
	a := New(p, ex, ModeAgent, dir)
	a.MaxSteps = 5
	return a, ex, dir
}

func autoEngine() *permissions.Engine {
	e := permissions.NewEngine()
	e.SetAuto(true)
	return e
}

func collect(t *testing.T, a *Agent, prompt string) ([]Event, error) {
	t.Helper()
	var events []Event
	err := a.Run(context.Background(), prompt, func(ev Event) { events = append(events, ev) })
	return events, err
}

func TestToolLoopAndText(t *testing.T) {
	p := newFake(
		[]provider.Event{text("writing "), td(0, "c1", "write_file", `{"path":"a.txt","content":"hello\n"}`)},
		[]provider.Event{text("done")},
	)
	a, _, dir := testAgent(t, p, autoEngine(), nil)
	events, err := collect(t, a, "create a.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil || string(data) != "hello\n" {
		t.Fatalf("file: %q %v", data, err)
	}
	var sawEnd, sawDone bool
	for _, ev := range events {
		if ev.Kind == EventToolEnd && ev.Outcome.Err == nil {
			sawEnd = true
		}
		if ev.Kind == EventDone && ev.State == StateDone {
			sawDone = true
		}
	}
	if !sawEnd || !sawDone {
		t.Fatalf("events: %+v", events)
	}
	hist := a.History()
	var toolMsg *conv.Message
	for i := range hist {
		if hist[i].Role == conv.RoleTool {
			toolMsg = &hist[i]
		}
	}
	if toolMsg == nil || toolMsg.ToolCallID != "c1" || toolMsg.Name != "write_file" {
		t.Fatalf("tool message: %+v", toolMsg)
	}
	if toolMsg.Content == "" {
		t.Fatal("tool content empty")
	}
}

func TestStepLimit(t *testing.T) {
	call := []provider.Event{td(0, "c", "list_files", `{}`)}
	p := newFake(call, call, call, call)
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.MaxSteps = 2
	_, err := collect(t, a, "loop")
	if err == nil || !strings.Contains(err.Error(), "step limit") {
		t.Fatalf("expected step limit, got %v", err)
	}
	if len(p.requests()) != 2 {
		t.Fatalf("expected 2 model calls, got %d", len(p.requests()))
	}
}

func TestToolErrorFedBack(t *testing.T) {
	p := newFake(
		[]provider.Event{td(0, "c1", "read_file", `{"path":"missing.txt"}`)},
		[]provider.Event{text("recovered")},
	)
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	if _, err := collect(t, a, "read missing"); err != nil {
		t.Fatal(err)
	}
	var content string
	for _, m := range a.History() {
		if m.Role == conv.RoleTool {
			content = m.Content
		}
	}
	if !strings.HasPrefix(content, "ERROR:") {
		t.Fatalf("tool error not reported to model: %q", content)
	}
}

func TestApprovalDeniedPreventsExecution(t *testing.T) {
	p := newFake(
		[]provider.Event{td(0, "c1", "write_file", `{"path":"denied.txt","content":"x"}`)},
		[]provider.Event{text("ok")},
	)
	perm := permissions.NewEngine() // no auto
	a, _, dir := testAgent(t, p, perm, denyApprover{})
	if _, err := collect(t, a, "write"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("denied tool still wrote the file")
	}
	var content string
	for _, m := range a.History() {
		if m.Role == conv.RoleTool {
			content = m.Content
		}
	}
	if !strings.HasPrefix(content, "DENIED:") {
		t.Fatalf("denial not fed back: %q", content)
	}
}

type denyApprover struct{}

func (denyApprover) Approve(context.Context, permissions.Request) (permissions.Choice, error) {
	return permissions.ChoiceDeny, nil
}

type allowApprover struct {
	mu   sync.Mutex
	seen []permissions.Request
}

func (a *allowApprover) Approve(_ context.Context, req permissions.Request) (permissions.Choice, error) {
	a.mu.Lock()
	a.seen = append(a.seen, req)
	a.mu.Unlock()
	return permissions.ChoiceAllowOnce, nil
}

func TestApprovalAllowed(t *testing.T) {
	p := newFake(
		[]provider.Event{td(0, "c1", "write_file", `{"path":"ok.txt","content":"x"}`)},
		[]provider.Event{text("ok")},
	)
	perm := permissions.NewEngine()
	ap := &allowApprover{}
	a, _, dir := testAgent(t, p, perm, ap)
	if _, err := collect(t, a, "write"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ok.txt")); err != nil {
		t.Fatal("approved tool did not run")
	}
	if len(ap.seen) != 1 || ap.seen[0].Tool != "write_file" {
		t.Fatalf("approver saw %+v", ap.seen)
	}
}

func TestInterruptedStreamDiscardsToolCalls(t *testing.T) {
	p := newFake([]provider.Event{td(0, "c1", "write_file", `{"path":"partial.txt","content":"x"}`)})
	p.errs = []error{io.ErrUnexpectedEOF}
	a, _, dir := testAgent(t, p, autoEngine(), nil)
	_, err := collect(t, a, "write")
	if err == nil {
		t.Fatal("expected stream error")
	}
	if _, err := os.Stat(filepath.Join(dir, "partial.txt")); !os.IsNotExist(err) {
		t.Fatal("tool from interrupted stream executed")
	}
}

func TestDuplicateToolCallIgnored(t *testing.T) {
	same := []provider.Event{td(0, "c1", "list_files", `{}`)}
	p := newFake(same, same, []provider.Event{text("done")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	if _, err := collect(t, a, "list twice"); err != nil {
		t.Fatal(err)
	}
	var toolMsgs []string
	for _, m := range a.History() {
		if m.Role == conv.RoleTool {
			toolMsgs = append(toolMsgs, m.Content)
		}
	}
	if len(toolMsgs) != 2 {
		t.Fatalf("expected 2 tool messages, got %d", len(toolMsgs))
	}
	if !strings.Contains(toolMsgs[1], "duplicate") {
		t.Fatalf("second call not marked duplicate: %q", toolMsgs[1])
	}
}

func TestMultipleToolCalls(t *testing.T) {
	p := newFake(
		[]provider.Event{
			td(0, "c1", "write_file", `{"path":"one.txt","content":"1"}`),
			td(1, "c2", "write_file", `{"path":"two.txt","content":"2"}`),
		},
		[]provider.Event{text("done")},
	)
	a, _, dir := testAgent(t, p, autoEngine(), nil)
	if _, err := collect(t, a, "two files"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.txt", "two.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s missing", name)
		}
	}
}

func TestToolArgsAccumulateAcrossChunks(t *testing.T) {
	p := newFake(
		[]provider.Event{
			{Text: "working"},
			{Text: " more"},
			td(0, "c1", "write_file", `{"path":"chunk`),
			td(0, "", "", `ed.txt","content":"z"}`),
		},
		[]provider.Event{text("ok")},
	)
	a, _, dir := testAgent(t, p, autoEngine(), nil)
	if _, err := collect(t, a, "chunked"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "chunked.txt")); err != nil {
		t.Fatal("chunked tool call was not accumulated")
	}
}

func TestCancellation(t *testing.T) {
	p := newFake([]provider.Event{text("never")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := a.Run(ctx, "hi", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestPlanModeHidesWriteTools(t *testing.T) {
	p := newFake([]provider.Event{text("plan")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.SetMode(ModePlan)
	if _, err := collect(t, a, "plan something"); err != nil {
		t.Fatal(err)
	}
	reqs := p.requests()
	if len(reqs) != 1 {
		t.Fatal("no request")
	}
	for _, d := range reqs[0].Tools {
		if d.Name == "write_file" || d.Name == "run_bash" {
			t.Fatalf("plan mode advertised %s", d.Name)
		}
	}
	foundRead := false
	for _, d := range reqs[0].Tools {
		if d.Name == "read_file" {
			foundRead = true
		}
	}
	if !foundRead {
		t.Fatal("plan mode should still allow reads")
	}
}

func TestNoToolsWhenProviderLacksSupport(t *testing.T) {
	p := newFake([]provider.Event{text("hi")})
	p.caps.Tools = false
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	if _, err := collect(t, a, "hello"); err != nil {
		t.Fatal(err)
	}
	if len(p.requests()[0].Tools) != 0 {
		t.Fatal("tools sent to a provider without tool support")
	}
}

func TestCompact(t *testing.T) {
	p := newFake([]provider.Event{text("a")}, []provider.Event{text("b")}, []provider.Event{text("c")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	for _, q := range []string{"one", "two", "three"} {
		if _, err := collect(t, a, q); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.History()) < 5 {
		t.Fatalf("history too short: %d", len(a.History()))
	}
	dropped := a.Compact(2)
	if dropped == 0 {
		t.Fatal("nothing compacted")
	}
	if len(a.History()) > 4 {
		t.Fatalf("history not trimmed: %d", len(a.History()))
	}
}

func TestMalformedToolCallSkipped(t *testing.T) {
	p := newFake(
		[]provider.Event{td(0, "c1", "write_file", `{bad json`)},
		[]provider.Event{text("done")},
	)
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	if _, err := collect(t, a, "bad"); err != nil {
		t.Fatal(err)
	}
	var content string
	for _, m := range a.History() {
		if m.Role == conv.RoleTool {
			content = m.Content
		}
	}
	if !strings.Contains(content, "malformed arguments") {
		t.Fatalf("malformed call not reported: %q", content)
	}
}
