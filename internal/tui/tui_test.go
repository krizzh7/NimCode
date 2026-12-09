package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/app"
	"github.com/nimcode/nimcode/internal/bench"
	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/credentials"
	"github.com/nimcode/nimcode/internal/memory"
	"github.com/nimcode/nimcode/internal/metrics"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/providers"
	"github.com/nimcode/nimcode/internal/review"
	"github.com/nimcode/nimcode/internal/sessions"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/update"
	"github.com/nimcode/nimcode/internal/verify"
	"github.com/nimcode/nimcode/internal/workspace"
)

type stubProvider struct{ model string }

func (s *stubProvider) Name() string      { return "fake" }
func (s *stubProvider) Model() string     { return s.model }
func (s *stubProvider) SetModel(m string) { s.model = m }
func (s *stubProvider) BaseURL() string   { return "http://fake" }
func (s *stubProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{Streaming: true, Tools: true}
}
func (s *stubProvider) Chat(context.Context, provider.Request) (provider.Stream, error) {
	return nil, errors.New("not used in UI tests")
}

func testModel(t testing.TB) (*Model, *Approver) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		Theme: "mocha", Model: "fake-model", Provider: "fake", Workspace: dir,
		Sidebar: true, MaxSteps: 5, ContextBudget: 1000,
	}
	ws, err := workspace.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := sessions.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	sess, err := store.Create(context.Background(), sessions.Session{Workspace: dir, Provider: "fake", Model: "fake-model"})
	if err != nil {
		t.Fatal(err)
	}
	ap := NewApprover()
	provReg := providers.New()
	if err := provReg.Register(providers.Provider{ID: "fake", Name: "Fake", Endpoint: "http://fake"}); err != nil {
		t.Fatal(err)
	}
	if err := provReg.AddKey("fake", providers.KeyProfile{ID: "k1", CredentialRef: "env:FAKE"}); err != nil {
		t.Fatal(err)
	}
	vault, err := credentials.Open(filepath.Join(dir, "credentials.json"), filepath.Join(dir, "credentials.key"))
	if err != nil {
		t.Fatal(err)
	}
	a := &app.App{
		Cfg:         cfg,
		WS:          ws,
		Perm:        permissions.NewEngine(),
		Agent:       agent.New(&stubProvider{model: "fake-model"}, nil, agent.ModeAgent, dir),
		Provider:    &stubProvider{model: "fake-model"},
		Store:       store,
		Session:     sess,
		Metrics:     metrics.New(),
		Approver:    ap,
		Providers:   provReg,
		Credentials: vault,
	}
	m := New(a, ap)
	m.input.Focus()
	m.ready = true
	m.width, m.height = 120, 40
	m.layout()
	return m, ap
}

func step(t *testing.T, m *Model, msg tea.Msg) (*Model, tea.Cmd) {
	t.Helper()
	out, cmd := m.Update(msg)
	mm, ok := out.(*Model)
	if !ok {
		t.Fatalf("unexpected model type %T", out)
	}
	return mm, cmd
}

func typeText(t *testing.T, m *Model, s string) *Model {
	t.Helper()
	for _, r := range s {
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

func TestViewAndResize(t *testing.T) {
	m, _ := testModel(t)
	v := m.View()
	if !strings.Contains(v, "NimCode") {
		t.Fatalf("header missing:\n%s", v)
	}
	for _, size := range [][2]int{{120, 40}, {80, 24}, {45, 12}, {200, 60}} {
		m, _ = step(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := m.View()
		if v == "" {
			t.Fatalf("empty view at %v", size)
		}
	}
}

func TestSidebarToggle(t *testing.T) {
	m, _ := testModel(t)
	if !strings.Contains(m.View(), "MODEL") {
		t.Fatal("sidebar not visible by default")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	if strings.Contains(m.View(), "PROVIDER") {
		t.Fatal("sidebar still visible after toggle")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlB})
	if !strings.Contains(m.View(), "PROVIDER") {
		t.Fatal("sidebar did not come back")
	}
}

func TestTypeAndSubmitSlashHelp(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/help")
	if m.input.Value() != "/help" {
		t.Fatalf("input: %q", m.input.Value())
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "" {
		t.Fatalf("input not cleared: %q", m.input.Value())
	}
	found := false
	for _, it := range m.items {
		if it.kind == "notice" && strings.Contains(it.text, "Commands") {
			found = true
		}
	}
	if !found {
		t.Fatalf("help output missing: %+v", m.items)
	}
}

func TestUnknownCommandSuggests(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/modl")})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	var text string
	for _, it := range m.items {
		if it.kind == "error" {
			text = it.text
		}
	}
	if !strings.Contains(text, "model") {
		t.Fatalf("no suggestion: %q", text)
	}
}

func TestPaletteFuzzyAndThemeSwitch(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlP})
	if !m.palette.open {
		t.Fatal("palette did not open")
	}
	m = typeText(t, m, "tokyo")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.palette.open {
		t.Fatal("palette did not close")
	}
	if m.theme.Name != "tokyo" {
		t.Fatalf("theme: %s", m.theme.Name)
	}
	if !strings.Contains(m.View(), "NimCode") {
		t.Fatal("view broken after theme switch")
	}
}

func TestThemeCommandInvalid(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/theme nope")})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	var last string
	for _, it := range m.items {
		last = it.text
	}
	if !strings.Contains(last, "unknown theme") {
		t.Fatalf("got %q", last)
	}
	if m.theme.Name != "mocha" {
		t.Fatal("theme changed on invalid name")
	}
}

func TestModeCommands(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/plan")})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.app.Agent.GetMode() != agent.ModePlan {
		t.Fatalf("mode: %s", m.app.Agent.GetMode())
	}
	if m.app.Perm.Mode() != permissions.ModePlan {
		t.Fatalf("permission mode: %s", m.app.Perm.Mode())
	}
}

func TestApprovalOverlayAllowOnce(t *testing.T) {
	m, ap := testModel(t)
	req := permissions.Request{Tool: "write_file", Class: permissions.ClassWrite, Paths: []string{"a.txt"}}
	got := make(chan permissions.Choice, 1)
	go func() {
		c, _ := ap.Approve(context.Background(), req)
		got <- c
	}()
	// Deliver the request as the UI would.
	deadline := time.After(2 * time.Second)
	for m.approval == nil {
		select {
		case r := <-ap.requests:
			m.approval = &r
		case <-deadline:
			t.Fatal("approval request never arrived")
		}
	}
	if !strings.Contains(m.View(), "Approval required") {
		t.Fatal("approval overlay not rendered")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if m.approval != nil {
		t.Fatal("approval not cleared")
	}
	select {
	case c := <-got:
		if c != permissions.ChoiceAllowOnce {
			t.Fatalf("choice: %s", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approver never received a decision")
	}
}

func TestApprovalDeny(t *testing.T) {
	m, ap := testModel(t)
	got := make(chan permissions.Choice, 1)
	go func() {
		c, _ := ap.Approve(context.Background(), permissions.Request{Tool: "run_bash", Class: permissions.ClassExec, Command: "ls"})
		got <- c
	}()
	select {
	case r := <-ap.requests:
		m.approval = &r
	case <-time.After(2 * time.Second):
		t.Fatal("no request")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.approval != nil {
		t.Fatal("approval overlay was not dismissed")
	}
	select {
	case c := <-got:
		if c != permissions.ChoiceDeny {
			t.Fatalf("choice: %s", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no decision")
	}
}

func TestStreamingEventsUpdateUI(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 8)
	m.streaming = true

	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventText, Text: "hello "}))
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventText, Text: "world"}))
	if len(m.items) != 1 || m.items[0].kind != "assistant" || m.items[0].text != "hello world" {
		t.Fatalf("items: %+v", m.items)
	}

	call := tools.Call{ID: "c1", Name: "read_file", Arguments: `{"path":"a.go"}`}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &call}))
	if len(m.items) != 2 || m.items[1].state != "running" {
		t.Fatalf("tool card: %+v", m.items)
	}
	out := tools.Outcome{Call: call, Result: tools.Result{Output: "package a", Duration: 5 * time.Millisecond}}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolEnd, Outcome: &out}))
	if m.items[1].state != "ok" || m.items[1].outcome == nil {
		t.Fatalf("tool outcome not applied: %+v", m.items[1])
	}

	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventDone, State: agent.StateDone}))
	if m.streaming {
		t.Fatal("still streaming after done")
	}
}

func TestDeniedToolCardState(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 4)
	m.streaming = true
	call := tools.Call{ID: "c1", Name: "write_file"}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &call}))
	out := tools.Outcome{Call: call, Err: &tools.DeniedError{Tool: "write_file", Reason: "deny"}}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolEnd, Outcome: &out}))
	if m.items[0].state != "denied" {
		t.Fatalf("state: %s", m.items[0].state)
	}
}

func TestConfirmClear(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/clear")})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.confirm == nil {
		t.Fatal("no confirmation shown")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if m.confirm != nil {
		t.Fatal("confirmation not dismissed")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/clear")})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.confirm != nil {
		t.Fatal("confirmation not executed")
	}
	if len(m.items) == 0 {
		t.Fatal("expected a cleared notice")
	}
}

func TestHistoryRecall(t *testing.T) {
	m, _ := testModel(t)
	m.history = []string{"/help", "/stats"}
	m.histIdx = len(m.history)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if m.input.Value() != "/stats" {
		t.Fatalf("recall: %q", m.input.Value())
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyUp})
	if m.input.Value() != "/help" {
		t.Fatalf("recall 2: %q", m.input.Value())
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyDown})
	if m.input.Value() != "/stats" {
		t.Fatalf("forward: %q", m.input.Value())
	}
}

func TestTabCompletesCommand(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/sta")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyTab})
	if m.input.Value() != "/stats " {
		t.Fatalf("completion: %q", m.input.Value())
	}
}

func TestAwaitingApprovalCardState(t *testing.T) {
	m, ap := testModel(t)
	m.events = make(chan agent.Event, 8)
	m.streaming = true
	call := tools.Call{ID: "c1", Name: "write_file"}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &call}))

	req := permissions.Request{Tool: "write_file", Class: permissions.ClassWrite, Paths: []string{"a.txt"}}
	got := make(chan permissions.Choice, 1)
	go func() {
		c, _ := ap.Approve(context.Background(), req)
		got <- c
	}()
	var delivered permissions.Request
	select {
	case delivered = <-ap.requests:
	case <-time.After(2 * time.Second):
		t.Fatal("no approval request")
	}
	m, _ = step(t, m, approvalMsg{req: delivered})
	if m.items[0].state != "awaiting" {
		t.Fatalf("card state: %s", m.items[0].state)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if m.items[0].state != "running" {
		t.Fatalf("card state after allow: %s", m.items[0].state)
	}
	select {
	case c := <-got:
		if c != permissions.ChoiceAllowOnce {
			t.Fatalf("choice: %s", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("decision not delivered")
	}
	// The tool result must still update the card after the awaiting phase.
	out := tools.Outcome{Call: call, Result: tools.Result{Output: "ok"}}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolEnd, Outcome: &out}))
	if m.items[0].state != "ok" {
		t.Fatalf("final state: %s", m.items[0].state)
	}
}

func TestResumeSearchAndDelete(t *testing.T) {
	m, _ := testModel(t)
	if err := m.app.Store.AppendMessage(context.Background(), m.app.Session.ID, conv.Message{Role: conv.RoleUser, Content: "unique-search-token"}); err != nil {
		t.Fatal(err)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/resume search unique-search-token")})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	found := false
	for _, it := range m.items {
		if it.kind == "notice" && strings.Contains(it.text, m.app.Session.ID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("search did not list the session: %+v", m.items)
	}

	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/resume delete " + m.app.Session.ID)})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.confirm == nil {
		t.Fatal("delete did not ask for confirmation")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if _, err := m.app.Store.Get(context.Background(), m.app.Session.ID); err == nil {
		t.Fatal("session was not deleted")
	}
}

func TestToolNavigationAndActivity(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 8)
	m.streaming = true
	c1 := tools.Call{ID: "1", Name: "read_file"}
	c2 := tools.Call{ID: "2", Name: "git_status"}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &c1}))
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &c2}))
	if len(m.activity) == 0 {
		t.Fatal("activity timeline is empty")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlG})
	if m.selectedTool != 0 {
		t.Fatalf("selected %d", m.selectedTool)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlG})
	if m.selectedTool != 1 {
		t.Fatalf("selected %d", m.selectedTool)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})
	if !m.items[1].expanded || m.items[0].expanded {
		t.Fatalf("toggle affected the wrong card: %+v", m.items)
	}
	out := tools.Outcome{Call: c1, Result: tools.Result{Duration: 10 * time.Millisecond}}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolEnd, Outcome: &out}))
	if m.toolOK != 1 || m.toolTime != 10*time.Millisecond {
		t.Fatalf("tool stats: ok=%d time=%s", m.toolOK, m.toolTime)
	}
	if !strings.Contains(m.View(), "TOOLS") {
		t.Fatal("sidebar does not show tool stats")
	}
}

func TestReviewPanel(t *testing.T) {
	m, _ := testModel(t)
	rep := review.Report{
		Files: 1, Added: 1,
		Findings: []review.Finding{{
			Rule: "insecure-tls", Severity: review.High, File: "a.go", Line: 3,
			Title: "disables TLS verification", Detail: "fix it",
		}},
	}
	m, _ = step(t, m, reviewMsg{report: rep})
	if len(m.items) != 1 || m.items[0].kind != "review" {
		t.Fatalf("items: %+v", m.items)
	}
	if m.reviewCount != 1 || m.reviewWorst != review.High {
		t.Fatalf("panel state: count=%d worst=%s", m.reviewCount, m.reviewWorst)
	}
	v := m.View()
	if !strings.Contains(v, "REVIEW") || !strings.Contains(v, "disables TLS verification") {
		t.Fatalf("view missing review panel:\n%s", v)
	}
}

func TestShiftTabCyclesModes(t *testing.T) {
	m, _ := testModel(t)
	want := []agent.Mode{agent.ModePlan, agent.ModeAsk, agent.ModeReview, agent.ModeAgent}
	for _, w := range want {
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyShiftTab})
		if got := m.app.Agent.GetMode(); got != w {
			t.Fatalf("mode: got %s want %s", got, w)
		}
	}
}

func TestDashboardAnimates(t *testing.T) {
	m, _ := testModel(t)
	m.pulse = 0
	first := m.View()
	m.pulse = 1
	second := m.View()
	if first == second {
		t.Fatal("dashboard does not change between animation frames")
	}
}

func TestContextGauge(t *testing.T) {
	m, _ := testModel(t)
	m.app.Metrics.SetCapacity(1000)
	m.app.Metrics.SetContextTokens(500)
	if !strings.Contains(m.View(), "50%") {
		t.Fatal("context utilization gauge missing")
	}
}

func TestVerifyReportPanel(t *testing.T) {
	m, _ := testModel(t)
	rep := verify.Report{
		Plan:    verify.Plan{Command: "go test ./..."},
		Initial: verify.Result{Executed: true, Passed: true},
		Final:   verify.Result{Executed: true, Passed: true},
		Success: true,
	}
	m, _ = step(t, m, verifyMsg{report: &rep})
	last := m.items[len(m.items)-1]
	if last.kind != "verify" || !strings.Contains(last.text, "PASS") {
		t.Fatalf("verify panel: %+v", last)
	}
	if m.verifying || m.state != "idle" {
		t.Fatalf("state: verifying=%v state=%s", m.verifying, m.state)
	}
}

func TestMemoryCountsPanel(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, memoryCountsMsg{confirmed: 3, proposed: 2})
	if m.memoryConfirmed != 3 || m.memoryProposed != 2 {
		t.Fatalf("counts: %d %d", m.memoryConfirmed, m.memoryProposed)
	}
	if !strings.Contains(m.View(), "3 confirmed") {
		t.Fatal("memory counts not rendered")
	}
}

func TestBenchmarkResultPanel(t *testing.T) {
	m, _ := testModel(t)
	res := bench.Result{
		Suite: "deterministic", StartedAt: time.Now(),
		Tasks:     []bench.TaskResult{{Name: "review", Completed: true, TestsPassed: true, Detail: "ok"}},
		Aggregate: bench.Aggregate{Tasks: 1, CompletionRate: 1, TestPassRate: 1, ReviewPrecision: 1},
	}
	m, _ = step(t, m, benchMsg{result: res, path: "/tmp/bench.json"})
	last := m.items[len(m.items)-1]
	if last.kind != "verify" || !strings.Contains(last.text, "Benchmark suite: deterministic") || !strings.Contains(last.text, "/tmp/bench.json") {
		t.Fatalf("benchmark panel: %+v", last)
	}
	if m.benchmarking {
		t.Fatal("still marked as running")
	}
}

func TestComparePanel(t *testing.T) {
	m, _ := testModel(t)
	results := []app.CompareResult{
		{Model: "model-a", Text: "answer from a", Duration: 10 * time.Millisecond, TTFT: 3 * time.Millisecond, TokensIn: 5, TokensOut: 9},
		{Model: "model-b", Err: errors.New("provider is down")},
	}
	m, _ = step(t, m, compareMsg{prompt: "which is better?", results: results})
	last := m.items[len(m.items)-1]
	if last.kind != "compare" || len(last.compares) != 2 {
		t.Fatalf("compare item: %+v", last)
	}
	v := m.View()
	for _, want := range []string{"Model comparison", "model-a", "model-b", "provider is down"} {
		if !strings.Contains(v, want) {
			t.Fatalf("view missing %q", want)
		}
	}
	if last.compares[0].Text != "answer from a" {
		t.Fatalf("comparison text lost: %+v", last.compares[0])
	}
	if m.comparing || m.state != "idle" {
		t.Fatalf("state: comparing=%v state=%s", m.comparing, m.state)
	}
}

func TestDashboardMouseHotspots(t *testing.T) {
	m, _ := testModel(t)
	_ = m.View()
	if len(m.hotspots) < 9 {
		t.Fatalf("expected nav and card hotspots, got %d", len(m.hotspots))
	}
	home := findHotspot(t, m, "nav-home")
	m, _ = step(t, m, tea.MouseMsg{X: home.x0, Y: home.y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.statusMsg != "home" {
		t.Fatalf("home nav did not activate: %q", m.statusMsg)
	}
	_ = m.View()
	card := findHotspot(t, m, "card-/help")
	m, _ = step(t, m, tea.MouseMsg{X: card.x0, Y: card.y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	found := false
	for _, it := range m.items {
		if it.kind == "notice" && strings.Contains(it.text, "Commands") {
			found = true
		}
	}
	if !found {
		t.Fatal("clicking the /help card did not execute /help")
	}
}

func findHotspot(t *testing.T, m *Model, id string) hotspot {
	t.Helper()
	for _, h := range m.hotspots {
		if h.id == id {
			return h
		}
	}
	t.Fatalf("hotspot %q not found", id)
	return hotspot{}
}

func TestSettingsAndAboutPanels(t *testing.T) {
	m, _ := testModel(t)
	_ = m.View()
	st := findHotspot(t, m, "nav-settings")
	m, _ = step(t, m, tea.MouseMsg{X: st.x0, Y: st.y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.panel != "settings" {
		t.Fatalf("settings panel not opened: %q", m.panel)
	}
	if !strings.Contains(m.View(), "Settings") {
		t.Fatal("settings panel not rendered")
	}
	auto := m.app.Perm.Auto()
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if m.app.Perm.Auto() == auto {
		t.Fatal("auto-approve toggle did not work")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.panel != "" {
		t.Fatal("panel did not close")
	}
	_ = m.View()
	ab := findHotspot(t, m, "nav-about")
	m, _ = step(t, m, tea.MouseMsg{X: ab.x0, Y: ab.y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if m.panel != "about" || !strings.Contains(m.View(), "Apache-2.0") {
		t.Fatalf("about panel: %q", m.panel)
	}
}

func TestHoverElevation(t *testing.T) {
	m, _ := testModel(t)
	_ = m.View()
	card := findHotspot(t, m, "card-/tools")
	m, _ = step(t, m, tea.MouseMsg{X: card.x0, Y: card.y0, Action: tea.MouseActionMotion})
	if m.hoverID != "card-/tools" {
		t.Fatalf("hover not tracked: %q", m.hoverID)
	}
}

func TestUpdateNotificationPanel(t *testing.T) {
	m, _ := testModel(t)
	m, _ = step(t, m, updateMsg{info: update.Info{Current: "3.2.0-dev", Latest: "4.0.0", URL: "https://example.com/rel", Newer: true}})
	v := m.View()
	for _, want := range []string{"Update available", "3.2.0-dev", "4.0.0", "nimcode update"} {
		if !strings.Contains(v, want) {
			t.Fatalf("update panel missing %q", want)
		}
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u"), Alt: true})
	if strings.Contains(m.View(), "Update available") {
		t.Fatal("alt+u did not dismiss the panel")
	}
	// Re-delivery of the same version must not reappear.
	m, _ = step(t, m, updateMsg{info: update.Info{Current: "3.2.0-dev", Latest: "4.0.0", Newer: true}})
	if strings.Contains(m.View(), "Update available") {
		t.Fatal("dismissed notification reappeared")
	}
	// No panel when up to date.
	m2, _ := testModel(t)
	m2, _ = step(t, m2, updateMsg{info: update.Info{Current: "4.0.0", Latest: "4.0.0"}})
	if strings.Contains(m2.View(), "Update available") {
		t.Fatal("panel shown when up to date")
	}
}
func TestIntegrationAndContinuityViews(t *testing.T) {
	m, _ := testModel(t)
	m.openContinuityView()
	if m.view != "continuity" {
		t.Fatalf("view: %q", m.view)
	}
	if !strings.Contains(m.View(), "Context & Continuity") {
		t.Fatal("continuity view did not render")
	}
	m.handleViewKey("esc")
	if m.view != "" {
		t.Fatal("esc did not close the view")
	}
	m.openIntegrationView()
	if m.view != "integration" || !strings.Contains(m.View(), "Integration") {
		t.Fatalf("integration view: %q", m.view)
	}
	m.handleViewKey("j")
	if m.viewOffset < 0 {
		t.Fatal("negative offset")
	}
	m.handleViewKey("q")
	if m.view != "" {
		t.Fatal("q did not close the view")
	}
}

func TestProviderAndKeyPanels(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/providers")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.panel != "providers" {
		t.Fatalf("panel: %q", m.panel)
	}
	v := m.View()
	for _, want := range []string{"Providers and API keys", "fake", "k1", "http://fake"} {
		if !strings.Contains(v, want) {
			t.Fatalf("provider panel missing %q", want)
		}
	}
	m.handlePanelKey(tea.KeyMsg{Type: tea.KeyEsc})
	m = typeText(t, m, "/keys")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.panel != "keys" || !strings.Contains(m.View(), "Stored credentials") {
		t.Fatalf("keys panel: %q", m.panel)
	}
}

func TestWorktreePanel(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/worktrees")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.panel != "worktrees" {
		t.Fatalf("panel: %q", m.panel)
	}
	v := m.View()
	if !strings.Contains(v, "Session worktrees") {
		t.Fatal("worktree panel did not render")
	}
	// A non-repository workspace is reported, not crashed on.
	if !strings.Contains(v, "Git") && !strings.Contains(v, "worktrees") {
		t.Fatalf("missing explanation:\n%s", v)
	}
}

func TestSlashHandlersDoNotPanicWithoutArgs(t *testing.T) {
	m, _ := testModel(t)
	mem, err := memory.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	m.app.Memory = mem
	for _, input := range []string{"/integrate", "/integrate   ", "/git", "/memory"} {
		m = typeText(t, m, input)
		before := len(m.items)
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if len(m.items) == before {
			t.Fatalf("%q produced no output", input)
		}
	}
}

func TestComposerHints(t *testing.T) {
	m, _ := testModel(t)
	if !strings.Contains(m.View(), "enter send") {
		t.Fatal("default composer hints missing")
	}
	m = typeText(t, m, "/int")
	if v := m.View(); !strings.Contains(v, "/integrate") {
		t.Fatalf("live command hint missing /integrate:\n%s", v)
	}
	m = typeText(t, m, "zzz")
	if v := m.View(); !strings.Contains(v, "no matching command") {
		t.Fatal("unknown command hint not shown")
	}
}

func TestHeaderShowsSessionAlias(t *testing.T) {
	m, _ := testModel(t)
	if m.app.Session == nil || m.app.Session.Alias == "" {
		t.Fatal("test session has no alias")
	}
	if !strings.Contains(m.View(), m.app.Session.Alias) {
		t.Fatalf("header does not show %q", m.app.Session.Alias)
	}
}

func TestComposerMetrics(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "hello")
	v := m.View()
	if !strings.Contains(v, "5 chars") {
		t.Fatal("character count missing")
	}
	if !strings.Contains(v, "fake-model") {
		t.Fatal("model line missing")
	}
}

func TestSlashSuggestionNavigation(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/")
	if !m.suggestOpen || len(m.suggestList) == 0 {
		t.Fatal("typing / did not open suggestions")
	}
	m = typeText(t, m, "int")
	found := false
	for _, s := range m.suggestList {
		if s.value == "/integrate" {
			found = true
		}
	}
	if !found {
		t.Fatalf("/integrate not suggested: %+v", m.suggestList)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyTab})
	if m.input.Value() != "/integrate " {
		t.Fatalf("tab completion: %q", m.input.Value())
	}
}

func TestArgumentSuggestions(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/integrate ")
	found := false
	for _, s := range m.suggestList {
		if s.value == "create" {
			found = true
		}
	}
	if !found {
		t.Fatalf("argument suggestions missing: %+v", m.suggestList)
	}
}

func TestSuggestionEscapeAndNormalText(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/")
	if !m.suggestOpen {
		t.Fatal("suggestions did not open")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.suggestOpen {
		t.Fatal("escape did not dismiss suggestions")
	}
	m.input.SetValue("")
	m = typeText(t, m, "hello")
	if m.suggestOpen {
		t.Fatal("suggestions opened for normal text")
	}
}

func TestRunSummaryAndHistory(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 8)
	m.runActive = true
	m.runStart = time.Now().Add(-2 * time.Second)
	m.runCommand = "explain the parser"

	call := tools.Call{ID: "c1", Name: "read_file", Arguments: `{"path":"a.go"}`}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &call}))
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventUsage, Usage: &provider.Usage{InputTokens: 10, OutputTokens: 4}}))
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventDone, State: agent.StateDone}))

	if len(m.runs) != 1 {
		t.Fatalf("runs: %d", len(m.runs))
	}
	r := m.runs[0]
	if r.Tools != 1 || r.In != 10 || r.Out != 4 || r.Result != "done" {
		t.Fatalf("run stat: %+v", r)
	}
	if r.Duration < time.Second {
		t.Fatalf("duration not measured: %s", r.Duration)
	}
	found := false
	for _, it := range m.items {
		if it.kind == "notice" && strings.Contains(it.text, "run summary") && strings.Contains(it.text, "in 10 / out 4") {
			found = true
		}
	}
	if !found {
		t.Fatal("run summary notice missing")
	}
	m = typeText(t, m, "/runs")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	last := m.items[len(m.items)-1]
	if !strings.Contains(last.text, "explain the parser") {
		t.Fatalf("/runs output: %q", last.text)
	}
}

func TestComposerActivity(t *testing.T) {
	m, _ := testModel(t)
	m.streaming = true
	m.state = "reasoning"
	m.currentTool = "read_file"
	if v := m.View(); !strings.Contains(v, "Running tool: read_file") {
		t.Fatal("tool activity not shown")
	}
	m.currentTool = ""
	if v := m.View(); !strings.Contains(v, "reasoning") {
		t.Fatal("thinking state not shown")
	}
	m.approval = &permissions.Request{Tool: "write_file"}
	if v := m.View(); !strings.Contains(v, "Awaiting approval") {
		t.Fatal("approval state not shown")
	}
}

func TestLogoIsVisibleInNavigation(t *testing.T) {
	m, _ := testModel(t)
	if v := m.View(); !strings.Contains(v, "███╗") {
		t.Fatal("NimCode monogram is not visible in the interface")
	}
	// It must still render in a shorter terminal on the dashboard.
	m, _ = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if v := m.View(); !strings.Contains(v, "███╗") {
		t.Fatal("monogram missing at 80x24")
	}
}

func TestContextMetricUnknownCapacity(t *testing.T) {
	if got := contextUsage(500, 0); strings.Contains(got, "/") || !strings.Contains(got, "500") {
		t.Fatalf("unknown capacity rendered as a ratio: %q", got)
	}
	if got := contextUsage(0, 0); got != "no usage yet" {
		t.Fatalf("empty usage: %q", got)
	}
	if got := contextUsage(500, 1000); got != "500 / 1000" {
		t.Fatalf("known capacity: %q", got)
	}
	m, _ := testModel(t)
	m.app.Metrics.SetCapacity(0)
	m.app.Metrics.SetContextTokens(500)
	v := m.View()
	if strings.Contains(v, "500/0") || strings.Contains(v, "500 / 0") {
		t.Fatal("invalid used/0 ratio rendered")
	}
	if !strings.Contains(v, "capacity unknown") {
		t.Fatal("unknown capacity is not labeled")
	}
}

func TestResponsiveWidths(t *testing.T) {
	m, _ := testModel(t)
	for _, tc := range []struct{ width, lmin, lmax, rmin, rmax int }{
		{80, 0, 0, 0, 0},
		{100, 18, 30, 0, 0},
		{120, 18, 30, 24, 38},
		{160, 18, 30, 24, 38},
	} {
		m.width = tc.width
		l, r := m.leftNavWidth(), m.sidebarWidth()
		if l < tc.lmin || l > tc.lmax || r < tc.rmin || r > tc.rmax {
			t.Fatalf("width %d: left=%d right=%d", tc.width, l, r)
		}
		if l+r >= tc.width {
			t.Fatalf("width %d: panels consume the terminal (%d+%d)", tc.width, l, r)
		}
	}
}

func TestErrorClassificationAndPanel(t *testing.T) {
	cases := map[string]string{
		"provider returned HTTP 401: unauthorized": "Authentication",
		"HTTP 429 rate limit exceeded":             "Rate limited",
		"maximum context length exceeded":          "Context limit",
		"context deadline exceeded":                "timed out",
		"dial tcp: connection refused":             "Network",
		"model not found (404)":                    "Model or endpoint",
		"weird internal failure":                   "Execution failed",
	}
	for text, want := range cases {
		title, cause, action := classifyError(text)
		if !strings.Contains(title, want) {
			t.Fatalf("%q classified as %q, want %q", text, title, want)
		}
		if cause != text || action == "" {
			t.Fatalf("classification lost detail for %q: %q %q", text, cause, action)
		}
	}
	m, _ := testModel(t)
	m.items = []chatItem{{kind: "error", text: "provider returned HTTP 401: unauthorized"}}
	m.renderItems()
	v := m.View()
	if !strings.Contains(v, "Authentication failed") || !strings.Contains(v, "Suggested action") {
		t.Fatal("error panel not rendered with an action")
	}
}

func TestStatusBarStates(t *testing.T) {
	m, _ := testModel(t)
	if v := m.View(); !strings.Contains(v, "Ready") {
		t.Fatal("idle state missing")
	}
	m.streaming = true
	m.runActive = true
	m.runStart = time.Now().Add(-3 * time.Second)
	m.runTools = 2
	v := m.View()
	if !strings.Contains(v, "Working") || !strings.Contains(v, "2 tools") {
		t.Fatal("working state missing tool count")
	}
	m.streaming = false
	m.lastError = true
	m.state = "failed"
	if v := m.View(); !strings.Contains(v, "Failed") {
		t.Fatal("failed state missing")
	}
}

func TestSessionsNavOpensPicker(t *testing.T) {
	m, _ := testModel(t)
	_ = m.View()
	h := findHotspot(t, m, "nav-sessions")
	m, _ = step(t, m, tea.MouseMsg{X: h.x0, Y: h.y0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.pickerOpen {
		t.Fatal("sessions navigation did not open the picker")
	}
}

func TestWorkingMessageInChat(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 8)
	m.streaming = true
	m.runActive = true
	m.runStart = time.Now()
	m.items = []chatItem{{kind: "status", text: "Working…"}}
	m.statusIdx = 0
	call := tools.Call{ID: "1", Name: "read_file", Arguments: `{"path":"a.go"}`}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventToolStart, Call: &call}))
	if !strings.Contains(m.items[0].text, "read_file") {
		t.Fatalf("tool phase not shown: %q", m.items[0].text)
	}
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventDone, State: agent.StateDone}))
	if m.items[0].kind != "status-done" || !strings.Contains(m.items[0].text, "completed") {
		t.Fatalf("completion row: %+v", m.items[0])
	}
}

func TestJumpToLatest(t *testing.T) {
	m, _ := testModel(t)
	for i := 0; i < 80; i++ {
		m.items = append(m.items, chatItem{kind: "notice", text: fmt.Sprintf("line %d", i)})
	}
	m.renderItems()
	m.vp.GotoTop()
	m.focus = "conv"
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnd})
	if !m.vp.AtBottom() {
		t.Fatal("end did not jump to the latest message")
	}
}

func TestModelAdd(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/model add new-model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	found := false
	for _, x := range m.app.Cfg.Models {
		if x == "new-model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("model not registered: %v", m.app.Cfg.Models)
	}
	m = typeText(t, m, "/model add new-model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.statusMsg, "already registered") {
		t.Fatalf("duplicate model accepted: %q", m.statusMsg)
	}
}

func TestFramesFitAndShowMessages(t *testing.T) {
	m, _ := testModel(t)
	m.items = []chatItem{
		{kind: "user", text: "hi"},
		{kind: "assistant", text: "Hello! How can I help you today?"},
	}
	m.renderItems()
	if !m.vp.AtBottom() {
		t.Fatal("new messages did not auto-scroll to the bottom")
	}
	for _, size := range [][2]int{{80, 24}, {120, 35}, {160, 45}} {
		frame := RenderFrame(m, size[0], size[1])
		lines := strings.Split(frame, "\n")
		for i, line := range lines {
			if w := lipgloss.Width(line); w > size[0] {
				t.Fatalf("%dx%d line %d is %d wide: %q", size[0], size[1], i, w, line)
			}
		}
		if len(lines) > size[1] {
			var numbered []string
			for i, l := range lines {
				numbered = append(numbered, fmt.Sprintf("%2d|%s", i, l))
			}
			t.Fatalf("%dx%d frame has %d lines:\n%s", size[0], size[1], len(lines), strings.Join(numbered, "\n"))
		}
		if !strings.Contains(frame, "hi") || !strings.Contains(frame, "How can I help") {
			t.Fatalf("%dx%d frame is missing a message", size[0], size[1])
		}
	}
}

func TestComposerCompactSingleHintLine(t *testing.T) {
	m, _ := testModel(t)
	if h := m.composerHeight(); h != 4 {
		t.Fatalf("empty composer height = %d, want 1 text row + border + hint", h)
	}
	v := m.View()
	if strings.Contains(v, "↵ send") {
		t.Fatal("duplicate send hint still rendered")
	}
	if !strings.Contains(v, "fake-model") || !strings.Contains(v, "enter send") {
		t.Fatal("hint line must contain the hint and the model on one line")
	}
	m = typeText(t, m, "one")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyCtrlJ})
	m = typeText(t, m, "two")
	iv := m.input.View()
	if strings.Count(iv, "❯") != 1 {
		t.Fatalf("prompt must appear only on the first row: %q", iv)
	}
	if strings.Contains(iv, "·") {
		t.Fatalf("continuation rows must not use filler symbols: %q", iv)
	}
	m.input.SetValue("")
	if h := m.composerHeight(); h != 4 {
		t.Fatalf("composer did not shrink after send: %d", h)
	}
}

func TestActivityIsLiveAndSingleSourced(t *testing.T) {
	m, _ := testModel(t)
	m.streaming = true
	m.runActive = true
	m.runStart = time.Now().Add(-5 * time.Second)
	m.lastEventAt = time.Now()
	m.items = []chatItem{{kind: "status", text: "FROZEN"}}
	m.statusIdx = 0

	first := m.activityText()
	if !strings.Contains(first, "5s") {
		t.Fatalf("first elapsed: %q", first)
	}
	// Later frames (ticks) must recompute elapsed, not reuse a stored string.
	m.runStart = time.Now().Add(-12 * time.Second)
	second := m.activityText()
	if first == second || !strings.Contains(second, "12s") {
		t.Fatalf("elapsed did not advance: %q -> %q", first, second)
	}
	// The transcript row renders the same live source, never its stored text.
	if v := m.View(); strings.Contains(v, "FROZEN") {
		t.Fatal("chat status row rendered a frozen string")
	}
	// Heartbeat when nothing arrives for a while.
	m.lastEventAt = time.Now().Add(-30 * time.Second)
	if hb := m.activityText(); !strings.Contains(hb, "Still waiting") {
		t.Fatalf("heartbeat missing: %q", hb)
	}
	// Real tool phases take precedence.
	m.currentTool = "read_file"
	if tool := m.activityText(); !strings.Contains(tool, "Running tool: read_file") {
		t.Fatalf("tool phase: %q", tool)
	}
}

func TestReasoningTokensInActivity(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 8)
	m.streaming = true
	m.runActive = true
	m.runStart = time.Now()
	m.lastEventAt = time.Now()
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventReasoning, Text: "a long stretch of private reasoning text"}))
	if m.reasoningTokens == 0 {
		t.Fatal("reasoning tokens were not counted")
	}
	text := m.activityText()
	if !strings.Contains(text, "reasoning tokens") {
		t.Fatalf("reasoning phase not shown: %q", text)
	}
}

func TestChatStatusRowUpdatesOnTick(t *testing.T) {
	m, _ := testModel(t)
	m.streaming = true
	m.runActive = true
	m.runStart = time.Now().Add(-5 * time.Second)
	m.lastEventAt = time.Now()
	m.items = []chatItem{{kind: "status"}}
	m.statusIdx = 0
	m.renderItems()
	if v := m.vp.View(); !strings.Contains(v, "5s") {
		t.Fatalf("initial chat row: %q", v)
	}
	m.runStart = time.Now().Add(-12 * time.Second)
	m, _ = step(t, m, tickMsg(time.Now()))
	v := m.vp.View()
	if !strings.Contains(v, "12s") || strings.Contains(v, "5s") {
		t.Fatalf("chat row did not update on tick: %q", v)
	}
}

func TestActivityHasNoDuplicatedParentheses(t *testing.T) {
	m, _ := testModel(t)
	m.streaming = true
	m.runActive = true
	m.runStart = time.Now().Add(-25 * time.Second)
	m.lastEventAt = time.Now().Add(-25 * time.Second)
	text := m.activityText()
	if strings.Count(text, "(") != 0 {
		t.Fatalf("parentheses reintroduced: %q", text)
	}
	if !strings.Contains(text, "Still waiting for the model") || !strings.Contains(text, "no tokens yet") {
		t.Fatalf("heartbeat text: %q", text)
	}
}

func TestTranscriptTurnStyling(t *testing.T) {
	m, _ := testModel(t)
	m.items = []chatItem{
		{kind: "user", text: "hi"},
		{kind: "assistant", text: "hello there"},
		{kind: "error", text: "provider returned HTTP 401: unauthorized"},
		{kind: "tool", call: &tools.Call{Name: "read_file"}, state: "running"},
	}
	m.renderItems()
	v := m.View()
	for _, want := range []string{"You", "NimCode", "Authentication failed", "Running tool: read_file"} {
		if !strings.Contains(v, want) {
			t.Fatalf("transcript missing %q", want)
		}
	}
	if strings.Count(v, "▌") < 6 {
		t.Fatalf("left bars missing on some lines: %d", strings.Count(v, "▌"))
	}
}

func TestModelCommandParsing(t *testing.T) {
	m, _ := testModel(t)
	before := m.app.Cfg.Model
	for _, input := range []string{"/model show", "/model list", "/model current", "/model", "/models"} {
		itemsBefore := len(m.items)
		m = typeText(t, m, input)
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if m.app.Cfg.Model != before {
			t.Fatalf("%q changed the model to %q", input, m.app.Cfg.Model)
		}
		if len(m.items) != itemsBefore {
			t.Fatalf("%q wrote to the transcript", input)
		}
		if len(m.modals) != 1 {
			t.Fatalf("%q did not open the model modal", input)
		}
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
		if len(m.modals) != 0 {
			t.Fatalf("%q modal did not close", input)
		}
	}
	// Unknown model: rejected, unchanged, with a suggestion in a toast.
	m = typeText(t, m, "/model fake-modl")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.app.Cfg.Model != before {
		t.Fatalf("invalid model was applied: %q", m.app.Cfg.Model)
	}
	if !strings.Contains(m.statusMsg, "No model named") {
		t.Fatalf("toast: %q", m.statusMsg)
	}
	// Extra arguments are rejected.
	m = typeText(t, m, "/model a b")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.app.Cfg.Model != before || !strings.Contains(m.statusMsg, "Unknown option") {
		t.Fatalf("extra args accepted: %q (%q)", m.app.Cfg.Model, m.statusMsg)
	}
	// Valid model switches with a toast, not a transcript line.
	if err := m.app.RegisterModel("second-model"); err != nil {
		t.Fatal(err)
	}
	itemsBefore := len(m.items)
	m = typeText(t, m, "/model second-model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.app.Cfg.Model != "second-model" {
		t.Fatalf("valid model not applied: %q", m.app.Cfg.Model)
	}
	if len(m.items) != itemsBefore || !strings.Contains(m.statusMsg, "second-model") {
		t.Fatalf("switch was not a toast: items=%d toast=%q", len(m.items), m.statusMsg)
	}
	// Forced unlisted model is applied with a warning.
	m = typeText(t, m, "/model --force unlisted-model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.app.Cfg.Model != "unlisted-model" {
		t.Fatalf("forced model not applied: %q", m.app.Cfg.Model)
	}
}

func TestModelModalOwnsKeyboard(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.modals) != 1 {
		t.Fatal("modal did not open")
	}
	m = typeText(t, m, "xyz")
	if m.input.Value() != "" {
		t.Fatalf("keys reached the chat input while the modal was open: %q", m.input.Value())
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyUp})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if len(m.modals) != 0 {
		t.Fatal("esc did not close the modal")
	}
	m = typeText(t, m, "hello")
	if m.input.Value() != "hello" {
		t.Fatalf("input did not regain focus: %q", m.input.Value())
	}
}

func TestModelPickerSwitchesWithoutTranscript(t *testing.T) {
	m, _ := testModel(t)
	if err := m.app.RegisterModel("second-model"); err != nil {
		t.Fatal(err)
	}
	m = typeText(t, m, "/model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	p := m.modals[0].(*modelPicker)
	for i := 0; i < 20 && p.list[p.index] != "second-model"; i++ {
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyDown})
		p = m.modals[0].(*modelPicker)
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.app.Cfg.Model != "second-model" {
		t.Fatalf("picker did not switch: %q", m.app.Cfg.Model)
	}
	if len(m.items) != 0 {
		t.Fatal("picker wrote to the transcript")
	}
	if !strings.Contains(m.statusMsg, "second-model") {
		t.Fatalf("no toast: %q", m.statusMsg)
	}
}
func TestModeSwitchesDoNotPolluteTranscript(t *testing.T) {
	m, _ := testModel(t)
	before := len(m.items)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyShiftTab})
	if len(m.items) != before {
		t.Fatal("shift+tab added a transcript entry")
	}
	if !strings.Contains(m.statusMsg, "plan") {
		t.Fatalf("no mode toast: %q", m.statusMsg)
	}
	m = typeText(t, m, "/review")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.items) != before {
		t.Fatal("/review added a transcript entry")
	}
}

func TestModelNotFoundOffersRevert(t *testing.T) {
	m, _ := testModel(t)
	m.events = make(chan agent.Event, 4)
	m.lastGoodModel = "good-model"
	m.app.Cfg.Model = "bad-model"
	m, _ = step(t, m, agentEventMsg(agent.Event{Kind: agent.EventError, Err: errors.New("provider returned HTTP 404: model not found")}))
	if m.confirm == nil || !strings.Contains(m.confirm.question, "good-model") {
		t.Fatalf("no revert offer: %+v", m.confirm)
	}
}

func TestOverlayKeepsBackgroundContent(t *testing.T) {
	row := "AAAA-left" + strings.Repeat("-", 40) + "right-BBBB"
	frame := strings.Join([]string{row, row, row, row, row}, "\n")
	modal := "╭────╮\n│ MN │\n╰────╯"
	out := overlayCentered(frame, modal, 60, 5)
	lines := strings.Split(out, "\n")
	if len(lines) != 5 {
		t.Fatalf("unexpected frame size: %d", len(lines))
	}
	found := false
	for _, line := range lines {
		if strings.Contains(line, "MN") {
			found = true
			if !strings.Contains(line, "AAAA-left") {
				t.Fatalf("left content lost: %q", line)
			}
			if !strings.Contains(line, "right-BBBB") {
				t.Fatalf("right content lost: %q", line)
			}
		}
	}
	if !found {
		t.Fatal("modal not rendered")
	}
}

func TestAPIKeyTypedInChatIsNotSent(t *testing.T) {
	m, _ := testModel(t)
	beforeItems := len(m.items)
	beforeHistory := len(m.history)
	key := "nvapi-abcdefghijklmnopqrstuvwxyz123456"
	m = typeText(t, m, key)
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.input.Value() != "" {
		t.Fatalf("key left in input: %q", m.input.Value())
	}
	if len(m.items) != beforeItems {
		t.Fatal("key reached the transcript")
	}
	if len(m.history) != beforeHistory {
		t.Fatal("key reached command history")
	}
	if len(m.app.Agent.History()) != 0 {
		t.Fatal("key reached the agent")
	}
	if !strings.Contains(m.statusMsg, "API key") {
		t.Fatalf("no warning: %q", m.statusMsg)
	}
	// Ordinary text is still accepted.
	m = typeText(t, m, "hello")
	if m.input.Value() != "hello" {
		t.Fatalf("normal input blocked: %q", m.input.Value())
	}
}

func TestAddModelFormStoresKeySafely(t *testing.T) {
	m, _ := testModel(t)
	m = typeText(t, m, "/model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if len(m.modals) != 2 {
		t.Fatalf("form not open: %d modals", len(m.modals))
	}
	form := m.modals[1].(*modelForm)
	// The key is required.
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(form.err, "required") {
		t.Fatalf("empty key accepted: %q", form.err)
	}
	key := "nvapi-testkey-abcdefghijklmnop123456"
	for _, r := range key {
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if providerPresets[form.providerIdx].ID != "nvidia" {
		t.Fatalf("provider not detected: %s", providerPresets[form.providerIdx].ID)
	}
	frame := m.View()
	if strings.Contains(frame, key) {
		t.Fatal("API key appears in the frame")
	}
	if !strings.Contains(frame, "••••") {
		t.Fatal("API key is not masked")
	}
	form.field = 2
	for _, r := range "test-model" {
		m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.modals) != 1 {
		t.Fatalf("form did not close: %d", len(m.modals))
	}
	ref := "provider.nvidia.test-model"
	if !m.app.Credentials.Has(ref) {
		t.Fatalf("credential not stored: %v", m.app.Credentials.Names())
	}
	if got, err := m.app.Credentials.Get(ref); err != nil || got != key {
		t.Fatalf("stored credential: %q %v", got, err)
	}
	for _, it := range m.items {
		if strings.Contains(it.text, key) {
			t.Fatal("key leaked into the transcript")
		}
	}
	if !strings.Contains(m.statusMsg, "Added test-model") {
		t.Fatalf("toast: %q", m.statusMsg)
	}
}

func TestModelModalFramesFit(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {120, 35}, {160, 45}} {
		m, _ := testModel(t)
		m.ready = true
		m.width, m.height = size[0], size[1]
		m.layout()
		m.openModelPicker()
		frame := RenderFrame(m, size[0], size[1])
		for i, line := range strings.Split(frame, "\n") {
			if w := lipgloss.Width(line); w > size[0] {
				t.Fatalf("%dx%d line %d is %d wide", size[0], size[1], i, w)
			}
		}
	}
}
