// Package tui implements the NimCode terminal interface with Bubble Tea.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/app"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/review"
	"github.com/nimcode/nimcode/internal/sessions"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/update"
	"github.com/nimcode/nimcode/internal/version"
	"github.com/nimcode/nimcode/internal/worktrees"
)

type chatItem struct {
	kind     string // user, assistant, notice, error, tool, review, verify, compare
	text     string
	call     *tools.Call
	outcome  *tools.Outcome
	report   *review.Report
	compares []app.CompareResult
	state    string
	expanded bool
	at       time.Time
}

type confirmState struct {
	question string
	action   func() tea.Cmd
}

// Model is the Bubble Tea application model.
type Model struct {
	app      *app.App
	approver *Approver

	width, height int
	ready         bool
	focus         string // "input" or "conv"

	vp      viewport.Model
	input   textarea.Model
	spinner spinner.Model

	theme  Theme
	styles Styles

	items        []chatItem
	assistantIdx int
	streaming    bool
	state        string
	lastError    bool
	events       chan agent.Event
	cancel       context.CancelFunc

	history      []string
	histIdx      int
	browsing     bool
	sidebarOn    bool
	palette      palette
	suggestOpen  bool
	suggestList  []suggestion
	suggestIndex int
	approval     *permissions.Request
	confirm      *confirmState
	statusMsg    string

	usageIn, usageOut int
	gitBranch         string
	changed           int
	sessionStart      time.Time

	activity        []string
	toolOK          int
	toolFail        int
	toolTime        time.Duration
	reviewCount     int
	reviewWorst     review.Severity
	selectedTool    int
	verifying       bool
	benchmarking    bool
	scheduling      bool
	runFinishing    bool
	currentTool     string
	updateAvailable *update.Info
	dismissedUpdate string
	comparing       bool
	memoryConfirmed int
	memoryProposed  int

	authCh       chan tea.Msg
	pickerOpen   bool
	pickerList   []sessions.Session
	pickerIndex  int
	view         string
	viewOffset   int
	worktreeSnap []worktrees.Worktree
	worktreeErr  string
	intSnap      integrationSnapshot
	contSnap     continuitySnapshot
	hotspots     []hotspot
	hoverID      string
	panel        string
	modals       []Modal
	pulse        int

	runActive       bool
	runStart        time.Time
	runCommand      string
	lastGoodModel   string
	lastEventAt     time.Time
	statusAt        time.Time
	runTools        int
	runIn           int
	runOut          int
	reasoningTokens int
	runs            []runStat
	memMB           int64
}

type agentEventMsg agent.Event
type agentDoneMsg struct{}
type gitInfoMsg struct {
	branch  string
	changed int
}
type tickMsg time.Time
type indexMsg struct{ err error }
type memoryCountsMsg struct {
	confirmed int
	proposed  int
	err       error
}

// New builds the TUI model.
func New(a *app.App, approver *Approver) *Model {
	th := ThemeByName(a.Cfg.Theme)
	m := &Model{
		app:          a,
		approver:     approver,
		theme:        th,
		styles:       NewStyles(th),
		sidebarOn:    a.Cfg.Sidebar,
		palette:      newPalette(),
		assistantIdx: -1,
		histIdx:      0,
		sessionStart: time.Now(),
		focus:        "input",
		state:        "idle",
		selectedTool: -1,
		statusIdx:    -1,
	}
	m.vp = viewport.New(80, 20)
	m.vp.MouseWheelEnabled = true
	if th.BG != "" {
		m.vp.Style = lipgloss.NewStyle().Background(color(th.BG))
	}
	m.input = textarea.New()
	m.input.Placeholder = "Message NimCode…  (/help for commands)"
	m.input.Prompt = "❯ "
	m.input.MaxHeight = 8
	m.input.CharLimit = 0
	m.input.ShowLineNumbers = false
	m.input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "alt+enter", "shift+enter"))
	m.input.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(lipgloss.Color(th.Accent)).Bold(true)
	m.input.FocusedStyle.Placeholder = lipgloss.NewStyle().Foreground(lipgloss.Color(th.Muted)).Italic(true)
	m.spinner = spinner.New(spinner.WithSpinner(spinner.Dot))
	m.spinner.Style = m.styles.Spinner
	return m
}

// sidebarOn is stored on Model and toggled by toggleSidebar.

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(
		m.input.Focus(),
		m.spinner.Tick,
		m.approver.wait(),
		m.gitInfoCmd(),
		m.memoryCountsCmd(),
		m.updateCheckCmd(),
		tea.ClearScreen,
		tickCmd(),
	)
}

func tickCmd() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func waitForEvent(ch <-chan agent.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return agentDoneMsg{}
		}
		return agentEventMsg(ev)
	}
}

func (m *Model) gitInfoCmd() tea.Cmd {
	a := m.app
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return gitInfoMsg{branch: a.GitBranch(ctx), changed: a.ChangedFiles(ctx)}
	}
}

func refreshIndexCmd(a *app.App) tea.Cmd {
	return func() tea.Msg { return indexMsg{err: a.RefreshIndex()} }
}

type updateMsg struct {
	info update.Info
	err  error
}

// updateCheckCmd checks for a newer release at most once per day. It never
// blocks the UI and failures are silent.
func (m *Model) updateCheckCmd() tea.Cmd {
	a := m.app
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		info, err := update.CheckCached(ctx, nil, update.DefaultAPI, version.Version, update.DefaultCachePath(a.Cfg.DataDir()), 24*time.Hour)
		return updateMsg{info: info, err: err}
	}
}

func (m *Model) memoryCountsCmd() tea.Cmd {
	a := m.app
	return func() tea.Msg {
		if a.Memory == nil {
			return memoryCountsMsg{}
		}
		c, p, err := a.Memory.Counts(context.Background())
		return memoryCountsMsg{confirmed: c, proposed: p, err: err}
	}
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		m.layout()
		m.renderItems()
		return m, tea.ClearScreen

	case tickMsg:
		m.pulse++
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		m.memMB = int64(ms.Alloc >> 20)
		if m.streaming {
			// The transcript row is part of the viewport content, so it must
			// be re-rendered for its elapsed time to advance.
			m.renderItems()
		}
		if m.statusMsg != "" && time.Since(m.statusAt) > 3*time.Second {
			m.statusMsg = ""
		}
		return m, tickCmd()

	case gitInfoMsg:
		m.gitBranch = msg.branch
		m.changed = msg.changed
		return m, nil

	case indexMsg:
		if msg.err != nil {
			m.statusMsg = "index refresh: " + msg.err.Error()
		}
		return m, nil

	case reviewMsg:
		if msg.err == nil || len(msg.report.Findings) > 0 {
			rep := msg.report
			m.items = append(m.items, chatItem{kind: "review", report: &rep, at: time.Now()})
			m.reviewCount = len(rep.Findings)
			m.reviewWorst = rep.Highest()
			m.activityAdd(fmt.Sprintf("review: %d finding(s)", len(rep.Findings)))
			m.renderItems()
			m.vp.GotoBottom()
		}
		if msg.err != nil {
			m.errored(msg.err.Error())
		}
		return m, nil

	case verifyMsg:
		m.verifying = false
		m.state = "idle"
		if msg.report != nil {
			rep := *msg.report
			m.items = append(m.items, chatItem{kind: "verify", text: rep.Render(), at: time.Now()})
			status := "fail"
			if rep.Success {
				status = "pass"
			}
			m.activityAdd("verify: " + status)
			m.renderItems()
			m.vp.GotoBottom()
		}
		if msg.err != nil {
			m.errored(msg.err.Error())
		}
		return m, m.memoryCountsCmd()

	case memoryCountsMsg:
		if msg.err == nil {
			m.memoryConfirmed = msg.confirmed
			m.memoryProposed = msg.proposed
		}
		return m, nil

	case mcpAuthURLMsg:
		m.notice("Open this URL to authorize MCP access:\n" + string(msg))
		return m, waitAuthMsg(m.authCh)

	case mcpAuthDoneMsg:
		if msg.err != nil {
			m.errored("MCP authorization: " + msg.err.Error())
		} else if msg.name != "" {
			m.notice("MCP server " + msg.name + " authorized")
		}
		m.authCh = nil
		return m, nil

	case benchMsg:
		m.benchmarking = false
		m.state = "idle"
		if msg.err != nil {
			m.errored(msg.err.Error())
		}
		if len(msg.result.Tasks) > 0 {
			text := msg.result.Render()
			if msg.path != "" {
				text += "\nsaved: " + msg.path
			}
			m.items = append(m.items, chatItem{kind: "verify", text: text, at: time.Now()})
			m.activityAdd(fmt.Sprintf("benchmark: %d tasks", len(msg.result.Tasks)))
			m.renderItems()
			m.vp.GotoBottom()
		}
		return m, nil

	case scheduleMsg:
		m.scheduling = false
		m.state = "idle"
		if msg.err != nil {
			m.errored(msg.err.Error())
		}
		if msg.res.Started > 0 {
			m.notice(fmt.Sprintf("schedule finished: %d completed, %d failed, %d cancelled of %d started",
				len(msg.res.Completed), len(msg.res.Failed), len(msg.res.Cancelled), msg.res.Started))
			m.activityAdd(fmt.Sprintf("schedule: %d/%d completed", len(msg.res.Completed), msg.res.Started))
		}
		return m, nil

	case compareMsg:
		m.comparing = false
		m.state = "idle"
		if msg.err != nil {
			m.errored(msg.err.Error())
			return m, nil
		}
		m.items = append(m.items, chatItem{kind: "compare", text: msg.prompt, compares: msg.results, at: time.Now()})
		m.activityAdd(fmt.Sprintf("compare: %d model(s)", len(msg.results)))
		m.renderItems()
		m.vp.GotoBottom()
		return m, nil

	case approvalMsg:
		req := msg.req
		m.approval = &req
		m.markAwaiting(true)
		return m, nil

	case approvalClosedMsg:
		return m, nil

	case agentEventMsg:
		return m, m.handleAgentEvent(agent.Event(msg))

	case agentDoneMsg:
		m.streaming = false
		m.runFinishing = false
		m.cancel = nil
		if m.state != "failed" && m.state != "cancelled" {
			m.state = "idle"
		} else if plan := m.app.RecoveryPlan(); plan != nil && len(plan.Restorable) > 0 {
			m.notice(fmt.Sprintf("failed task left %d recoverable file(s); run /recover", len(plan.Restorable)))
		}
		return m, tea.Batch(m.gitInfoCmd(), refreshIndexCmd(m.app))

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		if m.streaming {
			return m, cmd
		}
		return m, nil

	case updateMsg:
		if msg.err == nil && msg.info.Newer {
			info := msg.info
			m.updateAvailable = &info
		}
		m.layout()
		return m, nil

	case tea.MouseMsg:
		if msg.Action == tea.MouseActionMotion {
			m.updateHover(msg.X, msg.Y)
			return m, nil
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			if cmd, ok := m.handleHotspot(msg.X, msg.Y); ok {
				return m, cmd
			}
		}
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd

	case runResultMsg:
		o := msg.outcome
		c := o.Call
		m.items = append(m.items, chatItem{kind: "tool", call: &c, outcome: &o, state: outcomeState(o), at: time.Now()})
		m.renderItems()
		m.vp.GotoBottom()
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if n := len(m.modals); n > 0 {
		return m, m.modals[n-1].Update(m, msg)
	}
	if m.palette.open {
		return m, m.handlePaletteKey(msg)
	}
	if m.approval != nil {
		return m, m.handleApprovalKey(msg)
	}
	if m.confirm != nil {
		return m, m.handleConfirmKey(msg)
	}
	if m.pickerOpen {
		return m, m.handlePickerKey(msg)
	}
	if m.panel != "" {
		return m, m.handlePanelKey(msg)
	}
	if m.view != "" {
		m.handleViewKey(msg.String())
		return m, nil
	}

	if m.suggestOpen {
		switch msg.String() {
		case "up":
			m.moveSuggestion(-1)
			return m, nil
		case "down":
			m.moveSuggestion(1)
			return m, nil
		case "tab":
			m.acceptSuggestion()
			return m, nil
		case "esc":
			m.suggestOpen = false
			return m, nil
		}
	}

	switch msg.String() {
	case "alt+u":
		if m.updateAvailable != nil {
			m.dismissedUpdate = m.updateAvailable.Latest
			m.layout()
		}
		return m, nil
	case "alt+n":
		m.createSession()
		return m, nil
	case "alt+s":
		m.openSessionPicker()
		return m, nil
	case "ctrl+c":
		if m.streaming && m.cancel != nil {
			m.cancel()
			m.state = "interrupted"
			return m, nil
		}
		return m, tea.Quit
	case "ctrl+p":
		m.palette.open = true
		m.palette.query = ""
		m.palette.selected = 0
		m.suggestOpen = false
		return m, nil
	case "ctrl+b":
		m.toggleSidebar()
		return m, nil
	case "ctrl+g":
		m.cycleTool()
		return m, nil
	case "ctrl+o":
		m.toggleTool()
		return m, nil
	case "esc":
		if m.streaming && m.cancel != nil {
			m.cancel()
			m.state = "cancelling"
			return m, nil
		}
		m.statusMsg = ""
		return m, nil
	case "shift+tab":
		m.cycleMode()
		return m, nil
	case "tab":
		if m.focus == "input" && strings.HasPrefix(strings.TrimSpace(m.input.Value()), "/") && !strings.Contains(m.input.Value(), " ") {
			m.completeCommand()
			return m, nil
		}
		if m.focus == "input" {
			m.focus = "conv"
		} else {
			m.focus = "input"
			return m, m.input.Focus()
		}
		return m, nil
	}

	if m.focus == "conv" {
		switch msg.String() {
		case "i", "enter", "/":
			m.focus = "input"
			return m, m.input.Focus()
		case "end", "G":
			m.vp.GotoBottom()
			return m, nil
		}
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	}

	switch msg.String() {
	case "enter":
		return m, m.submit()
	case "pgup", "pgdown":
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	case "up", "down":
		if m.input.Value() == "" || m.browsing {
			if m.historyMove(msg.String()) {
				return m, nil
			}
		}
	}
	// Grow before an explicit newline is inserted, otherwise the textarea's
	// internal viewport scrolls to the bottom and never comes back.
	if k := msg.String(); k == "ctrl+j" || k == "shift+enter" || k == "alt+enter" {
		lines := strings.Count(m.input.Value(), "\n") + 2
		if lines > m.input.MaxHeight {
			lines = m.input.MaxHeight
		}
		m.input.SetHeight(lines)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.syncInputHeight()
	m.refreshSuggestions()
	m.layout()
	return m, cmd
}

func (m *Model) handleApprovalKey(msg tea.KeyMsg) tea.Cmd {
	var choice permissions.Choice
	switch msg.String() {
	case "a", "y", "enter":
		choice = permissions.ChoiceAllowOnce
	case "s":
		choice = permissions.ChoiceAllowSession
	case "d", "n", "esc":
		choice = permissions.ChoiceDeny
	default:
		return nil
	}
	m.approver.decide(choice)
	m.approval = nil
	label := "denied"
	switch choice {
	case permissions.ChoiceAllowOnce:
		label = "allowed once"
		m.markAwaiting(false)
	case permissions.ChoiceAllowSession:
		label = "allowed for this session"
		m.markAwaiting(false)
	}
	m.notice("permission " + label)
	return m.approver.wait()
}

// markAwaiting moves the most recent tool card between running and awaiting
// approval so the card reflects what is actually happening.
// toolIndexes lists chat items that are tool cards.
func (m *Model) toolIndexes() []int {
	var out []int
	for i := range m.items {
		if m.items[i].kind == "tool" {
			out = append(out, i)
		}
	}
	return out
}

// cycleTool selects the next tool card for diff navigation.
// cycleMode rotates agent → plan → ask → review → agent.
func (m *Model) cycleMode() {
	modes := []agent.Mode{agent.ModeAgent, agent.ModePlan, agent.ModeAsk, agent.ModeReview}
	cur := m.app.Agent.GetMode()
	next := modes[0]
	for i, mode := range modes {
		if mode == cur {
			next = modes[(i+1)%len(modes)]
			break
		}
	}
	m.app.SetMode(next)
	m.toast("mode: " + modeLabel(next))
}

// toast shows a short-lived status message instead of a transcript entry.
func (m *Model) toast(text string) {
	m.statusMsg = text
	m.statusAt = time.Now()
}

func (m *Model) cycleTool() {
	idxs := m.toolIndexes()
	if len(idxs) == 0 {
		m.selectedTool = -1
		m.statusMsg = "no tool cards"
		return
	}
	pos := -1
	for i, idx := range idxs {
		if idx == m.selectedTool {
			pos = i
			break
		}
	}
	pos = (pos + 1) % len(idxs)
	m.selectedTool = idxs[pos]
	m.statusMsg = fmt.Sprintf("tool card %d/%d selected (ctrl+o toggles)", pos+1, len(idxs))
}

// toggleTool expands the selected card, or every card when none is selected.
func (m *Model) toggleTool() {
	if m.selectedTool >= 0 && m.selectedTool < len(m.items) && m.items[m.selectedTool].kind == "tool" {
		m.items[m.selectedTool].expanded = !m.items[m.selectedTool].expanded
		m.renderItems()
		return
	}
	anyCollapsed := false
	for i := range m.items {
		if m.items[i].kind == "tool" && !m.items[i].expanded {
			anyCollapsed = true
		}
	}
	for i := range m.items {
		if m.items[i].kind == "tool" {
			m.items[i].expanded = anyCollapsed
		}
	}
	m.renderItems()
}

// activityAdd records an entry for the sidebar timeline.
func (m *Model) activityAdd(s string) {
	if s == "" {
		return
	}
	if n := len(m.activity); n > 0 && m.activity[n-1] == s {
		return
	}
	m.activity = append(m.activity, s)
	if len(m.activity) > 6 {
		m.activity = m.activity[len(m.activity)-6:]
	}
}

func (m *Model) markAwaiting(on bool) {
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].kind != "tool" {
			continue
		}
		if on && m.items[i].state == "running" {
			m.items[i].state = "awaiting"
		} else if !on && m.items[i].state == "awaiting" {
			m.items[i].state = "running"
		}
		break
	}
	m.renderItems()
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "y", "enter":
		action := m.confirm.action
		m.confirm = nil
		if action != nil {
			return action()
		}
	case "n", "esc", "q":
		m.confirm = nil
	}
	return nil
}

func (m *Model) historyMove(dir string) bool {
	if len(m.history) == 0 {
		return false
	}
	if !m.browsing {
		m.browsing = true
		m.histIdx = len(m.history)
	}
	if dir == "up" {
		if m.histIdx > 0 {
			m.histIdx--
			m.input.SetValue(m.history[m.histIdx])
			m.input.CursorEnd()
			m.suggestOpen = false
			return true
		}
		return true
	}
	// down
	if m.histIdx < len(m.history)-1 {
		m.histIdx++
		m.input.SetValue(m.history[m.histIdx])
	} else {
		m.histIdx = len(m.history)
		m.input.SetValue("")
		m.browsing = false
	}
	m.input.CursorEnd()
	m.suggestOpen = false
	return true
}

func (m *Model) completeCommand() {
	val := strings.TrimPrefix(strings.TrimSpace(m.input.Value()), "/")
	var matches []string
	for _, n := range commandsNames() {
		if strings.HasPrefix(n, val) {
			matches = append(matches, n)
		}
	}
	if len(matches) == 1 {
		m.input.SetValue("/" + matches[0] + " ")
		m.input.CursorEnd()
	}
}

func commandsNames() []string {
	return commandNames()
}

func (m *Model) submit() tea.Cmd {
	raw := strings.TrimSpace(m.input.Value())
	if raw == "" || m.streaming {
		if m.streaming {
			m.statusMsg = "agent is running · ctrl+c cancels"
		}
		return nil
	}
	if looksLikeAPIKey(raw) {
		// Never send or store a credential typed into chat.
		m.input.SetValue("")
		m.input.CursorEnd()
		m.syncInputHeight()
		m.toast("That looks like an API key. Not sent. Open /model to add it safely.")
		return nil
	}
	m.history = append(m.history, raw)
	m.histIdx = len(m.history)
	m.browsing = false
	m.input.SetValue("")
	m.input.CursorEnd()
	m.layout()
	if strings.HasPrefix(raw, "/") {
		return m.executeSlash(raw)
	}
	m.items = append(m.items, chatItem{kind: "user", text: raw, at: time.Now()})
	m.runActive = true
	m.runStart = time.Now()
	m.runCommand = raw
	m.runTools, m.runIn, m.runOut = 0, 0, 0
	m.reasoningTokens = 0
	return m.startRun(func(ctx context.Context, em func(agent.Event)) error {
		return m.app.Send(ctx, raw, em)
	})
}

// startRun launches a background run (single agent or team pipeline) and
// streams its events into the UI.
func (m *Model) startRun(run func(context.Context, func(agent.Event)) error) tea.Cmd {
	m.assistantIdx = -1
	m.streaming = true
	m.runFinishing = false
	m.lastError = false
	m.state = "reasoning"
	m.activity = nil
	m.lastEventAt = time.Now()
	m.items = append(m.items, chatItem{kind: "status", at: time.Now()})
	m.statusIdx = len(m.items) - 1
	m.renderItems()
	m.vp.GotoBottom()

	events := make(chan agent.Event, 256)
	m.events = events
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	go func() {
		defer close(events)
		_ = run(ctx, func(ev agent.Event) { events <- ev })
	}()
	return tea.Batch(waitForEvent(events), m.spinner.Tick)
}

func (m *Model) handleAgentEvent(ev agent.Event) tea.Cmd {
	m.lastEventAt = time.Now()
	switch ev.Kind {
	case agent.EventText:
		if m.statusIdx >= 0 && m.statusIdx < len(m.items) && m.items[m.statusIdx].kind == "status" {
			m.items[m.statusIdx].text = "Streaming response…"
		}
		if m.assistantIdx < 0 || m.assistantIdx >= len(m.items) || m.items[m.assistantIdx].kind != "assistant" {
			m.items = append(m.items, chatItem{kind: "assistant", at: time.Now()})
			m.assistantIdx = len(m.items) - 1
		}
		m.items[m.assistantIdx].text += ev.Text
		m.renderItems()
	case agent.EventToolStart:
		if ev.Call != nil {
			c := *ev.Call
			m.items = append(m.items, chatItem{kind: "tool", call: &c, state: "running", at: time.Now()})
			m.assistantIdx = -1
			m.activityAdd("→ " + c.Name)
			m.currentTool = c.Name
			if m.runActive {
				m.runTools++
			}
			m.renderItems()
		}
	case agent.EventToolEnd:
		if ev.Outcome != nil {
			o := *ev.Outcome
			for i := len(m.items) - 1; i >= 0; i-- {
				if m.items[i].kind != "tool" || (m.items[i].state != "running" && m.items[i].state != "awaiting") {
					continue
				}
				if o.Call.ID != "" && m.items[i].call != nil && m.items[i].call.ID != o.Call.ID {
					continue
				}
				m.items[i].outcome = &o
				m.items[i].state = outcomeState(o)
				break
			}
			m.currentTool = ""
			m.toolTime += o.Result.Duration
			if o.Err == nil {
				m.toolOK++
				m.activityAdd(fmt.Sprintf("✓ %s %s", o.Call.Name, o.Result.Duration.Round(time.Millisecond)))
			} else {
				m.toolFail++
				m.activityAdd(fmt.Sprintf("✗ %s", o.Call.Name))
			}
			m.renderItems()
		}
	case agent.EventReasoning:
		m.reasoningTokens += len(ev.Text)/4 + 1
		m.renderItems()

	case agent.EventUsage:
		if ev.Usage != nil {
			m.usageIn += ev.Usage.InputTokens
			m.usageOut += ev.Usage.OutputTokens
			if m.runActive {
				m.runIn += ev.Usage.InputTokens
				m.runOut += ev.Usage.OutputTokens
			}
		}
	case agent.EventState:
		if m.state != string(ev.State) {
			m.state = string(ev.State)
			m.activityAdd("· " + m.state)
			m.updateStatusItem()
		}
	case agent.EventNotice:
		m.notice(ev.Text)
	case agent.EventError:
		m.lastError = true
		m.activityAdd("! error")
		if ev.Err != nil {
			m.errored(ev.Err.Error())
			if isModelNotFound(ev.Err.Error()) && m.lastGoodModel != "" && m.lastGoodModel != m.app.Cfg.Model {
				revert := m.lastGoodModel
				bad := m.app.Cfg.Model
				m.confirm = &confirmState{
					question: fmt.Sprintf("Model %q failed. Switch back to %q?", bad, revert),
					action: func() tea.Cmd {
						if err := m.app.SwitchModel(revert); err != nil {
							m.errored(err.Error())
							return nil
						}
						m.notice("switched back to " + revert)
						return nil
					},
				}
			}
		}
	case agent.EventDone:
		m.streaming = false
		m.runFinishing = true
		m.currentTool = ""
		m.cancel = nil
		m.state = string(ev.State)
		m.activityAdd("run " + m.state)
		if m.runActive {
			m.finishRun(m.state)
			m.runActive = false
		}
		m.finalizeStatus()
		m.renderItems()
	}
	return waitForEvent(m.events)
}

// createSession makes a new session and switches to it.
func (m *Model) createSession() {
	ctx, cancel := m.bg()
	defer cancel()
	sess, err := m.app.NewSession(ctx)
	if err != nil {
		m.errored(err.Error())
		return
	}
	m.items = nil
	m.assistantIdx = -1
	m.renderItems()
	m.notice("created " + sess.Alias + " (" + sess.ID + ")")
}

// openSessionPicker loads sessions and shows the switcher.
func (m *Model) openSessionPicker() {
	ctx, cancel := m.bg()
	defer cancel()
	list, err := m.app.Sessions(ctx)
	if err != nil {
		m.errored(err.Error())
		return
	}
	m.pickerList = list
	m.pickerIndex = 0
	for i, sess := range list {
		if m.app.Session != nil && sess.ID == m.app.Session.ID {
			m.pickerIndex = i
		}
	}
	m.pickerOpen = true
}

func (m *Model) handlePickerKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "alt+s":
		m.pickerOpen = false
	case "up", "k":
		if m.pickerIndex > 0 {
			m.pickerIndex--
		}
	case "down", "j":
		if m.pickerIndex < len(m.pickerList)-1 {
			m.pickerIndex++
		}
	case "enter":
		if len(m.pickerList) == 0 {
			m.pickerOpen = false
			return nil
		}
		sel := m.pickerList[m.pickerIndex]
		m.pickerOpen = false
		ctx, cancel := m.bg()
		defer cancel()
		msgs, err := m.app.SwitchSession(ctx, sel.ID)
		if err != nil {
			m.errored(err.Error())
			return nil
		}
		m.loadMessages(msgs)
		m.notice("switched to " + sel.Alias)
	}
	return nil
}

func (m *Model) pickerView() string {
	var b strings.Builder
	b.WriteString(m.styles.Accent.Bold(true).Render("Sessions") + "\n\n")
	if len(m.pickerList) == 0 {
		b.WriteString(m.styles.Muted.Render("no sessions") + "\n")
	}
	for i, sess := range m.pickerList {
		mark := " "
		if m.app.Session != nil && sess.ID == m.app.Session.ID {
			mark = "*"
		}
		line := fmt.Sprintf("%s %-12s %-9s %-12s %s/%s  %s", mark, sess.Alias, sess.Status, sess.Role, sess.Provider, sess.Model, truncate(sess.Title, 30))
		if i == m.pickerIndex {
			b.WriteString(m.styles.PaletteSel.Render(line) + "\n")
		} else {
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("\n" + m.styles.Muted.Render("↑/↓ select · enter switch · esc close · alt+n new"))
	return m.styles.Palette.Width(90).Render(strings.TrimRight(b.String(), "\n"))
}

// updateStatusItem refreshes the live working row in the conversation.
func (m *Model) updateStatusItem() {
	if m.statusIdx < 0 || m.statusIdx >= len(m.items) || m.items[m.statusIdx].kind != "status" {
		return
	}
	m.items[m.statusIdx].text = m.activityText()
	m.renderItems()
}

// finalizeStatus turns the live row into a completion row.
func (m *Model) finalizeStatus() {
	if m.statusIdx < 0 || m.statusIdx >= len(m.items) || m.items[m.statusIdx].kind != "status" {
		return
	}
	text := "✓ completed"
	if m.lastError {
		text = "✗ failed"
	}
	if len(m.runs) > 0 {
		text += " in " + m.runs[0].Duration.Round(time.Second).String()
	}
	m.items[m.statusIdx].kind = "status-done"
	m.items[m.statusIdx].text = text
	m.statusIdx = -1
}

// runStat is one completed agent run.
type runStat struct {
	Command  string
	Session  string
	Model    string
	Start    time.Time
	Duration time.Duration
	In       int
	Out      int
	Tools    int
	Result   string
}

// finishRun records a completed run and posts a summary with real values.
func (m *Model) finishRun(result string) {
	dur := time.Since(m.runStart)
	session := "-"
	if m.app.Session != nil {
		session = m.app.Session.Alias
	}
	stat := runStat{
		Command: truncate(m.runCommand, 60), Session: session, Model: m.app.Cfg.Model,
		Start: m.runStart, Duration: dur, In: m.runIn, Out: m.runOut, Tools: m.runTools, Result: result,
	}
	m.runs = append([]runStat{stat}, m.runs...)
	if len(m.runs) > 50 {
		m.runs = m.runs[:50]
	}
	line1 := fmt.Sprintf("run summary · %s", dur.Round(100*time.Millisecond))
	if m.width >= 110 {
		line1 += " · " + m.app.Cfg.Model
	}
	line1 += fmt.Sprintf(" · %d tool(s)", m.runTools)
	line2 := fmt.Sprintf("in %d / out %d tokens · %s", m.runIn, m.runOut, result)
	m.notice(line1 + "\n" + line2)
}

func outcomeState(o tools.Outcome) string {
	if o.Err == nil {
		return "ok"
	}
	var denied *tools.DeniedError
	if errors.As(o.Err, &denied) {
		return "denied"
	}
	return "failed"
}

// paintFrame fills every cell with the theme background so stale terminal
// content cannot show through. It is skipped off-terminal (tests, pipes) and
// when NO_COLOR is set, keeping golden output deterministic.
func (m *Model) paintFrame(view string) string {
	if m.theme.BG == "" || os.Getenv("NO_COLOR") != "" {
		return view
	}
	if info, err := os.Stdout.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return view
	}
	open := ansiBackground(m.theme.BG)
	if open == "" {
		return view
	}
	const reset = "\x1b[0m"
	lines := strings.Split(view, "\n")
	for i, line := range lines {
		line = strings.ReplaceAll(line, reset, reset+open)
		if w := lipgloss.Width(line); w < m.width {
			line += open + strings.Repeat(" ", m.width-w)
		}
		lines[i] = open + line + reset
	}
	for len(lines) < m.height {
		lines = append(lines, open+strings.Repeat(" ", m.width)+reset)
	}
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	return strings.Join(lines, "\n")
}

// RenderFrame renders exactly one frame at a fixed size. It is used by the
// --dump-frame debug flag and by tests.
func RenderFrame(m *Model, width, height int) string {
	m.width, m.height, m.ready = width, height, true
	m.layout()
	out, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	if mm, ok := out.(*Model); ok {
		return mm.View()
	}
	return m.View()
}

// View implements tea.Model.
func (m *Model) View() string {
	if !m.ready {
		return "starting NimCode…\n"
	}
	m.hotspots = nil
	header := m.headerView()
	leftW := m.leftNavWidth()
	center := m.vp.View()
	left := ""
	if leftW > 0 {
		left = m.leftNavView(leftW, m.vp.Height, 1)
	}
	switch {
	case m.view == "integration":
		center = m.integrationView(m.vp.Height)
	case m.view == "continuity":
		center = m.continuityView(m.vp.Height)
	case len(m.items) == 0:
		center = m.dashboardView(m.vp.Width, m.vp.Height, 1, leftW)
	}
	right := ""
	if sw := m.sidebarWidth(); sw > 0 {
		right = m.sidebarView(sw, m.vp.Height)
	}
	main := lipgloss.JoinHorizontal(lipgloss.Top, left, center, right)
	switch {
	case m.approval != nil:
		m.hotspots = nil
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.approvalView())
	case m.palette.open:
		m.hotspots = nil
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.paletteView())
	case m.confirm != nil:
		m.hotspots = nil
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.confirmView())
	case m.panel != "":
		m.hotspots = nil
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.panelView())
	case m.pickerOpen:
		m.hotspots = nil
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.pickerView())
	}
	composer := m.composerView()
	status := m.statusView()
	parts := []string{header}
	if notice, n := m.updateNotice(); n > 0 {
		parts = append(parts, notice)
	}
	parts = append(parts, main)
	if m.suggestOpen {
		parts = append(parts, m.suggestionView())
	}
	parts = append(parts, composer, status)
	frame := lipgloss.JoinVertical(lipgloss.Left, parts...)
	if n := len(m.modals); n > 0 {
		frame = overlayCentered(frame, m.modals[n-1].View(m, m.width, m.height), m.width, m.height)
	}
	return m.paintFrame(frame)
}

func (m *Model) layout() {
	if !m.ready {
		return
	}
	sw := m.sidebarWidth()
	contentW := m.width - sw - m.leftNavWidth()
	if contentW < 20 {
		contentW = 20
	}
	m.vp.Width = contentW
	m.input.SetWidth(m.width - 6)
	h := m.height - 1 - 1 - m.composerHeight() - m.suggestionHeight()
	if m.updateAvailable != nil && m.updateAvailable.Latest != m.dismissedUpdate {
		h--
	}
	if h < 3 {
		h = 3
	}
	m.vp.Height = h
}

// syncInputHeight grows the textarea with its content, bounded by MaxHeight.
func (m *Model) syncInputHeight() {
	lines := strings.Count(m.input.Value(), "\n") + 1
	if lines > m.input.MaxHeight {
		lines = m.input.MaxHeight
	}
	if lines < 1 {
		lines = 1
	}
	m.input.SetHeight(lines)
}

func (m *Model) composerHeight() int {
	lines := strings.Count(m.input.Value(), "\n") + 1
	if lines > 6 {
		lines = 6
	}
	return lines + 4 // border + hint footer + model line
}

// updateNotice renders the dismissable update strip when a newer release is
// known. It is hidden once dismissed for that version.
func (m *Model) updateNotice() (string, int) {
	if m.updateAvailable == nil || m.updateAvailable.Latest == m.dismissedUpdate {
		return "", 0
	}
	info := m.updateAvailable
	text := fmt.Sprintf("✨ Update available: %s → %s   ·   run: nimcode update   ·   alt+u dismiss", info.Current, info.Latest)
	if info.URL != "" {
		text += "   ·   " + info.URL
	}
	return m.styles.Warn.Width(m.width).Render(truncate(text, m.width-2)), 1
}

// updateNotice renders the dismissable update strip when a newer release is
// known. It is hidden once dismissed for that version.
func (m *Model) updateNotice() (string, int) {
	if m.updateAvailable == nil || m.updateAvailable.Latest == m.dismissedUpdate {
		return "", 0
	}
	info := m.updateAvailable
	text := fmt.Sprintf("✨ Update available: %s → %s   ·   run: nimcode update   ·   alt+u dismiss", info.Current, info.Latest)
	if info.URL != "" {
		text += "   ·   " + info.URL
	}
	return m.styles.Warn.Width(m.width).Render(truncate(text, m.width-2)), 1
}

// updateNotice renders the dismissable update strip when a newer release is
// known. It is hidden once dismissed for that version.
func (m *Model) updateNotice() (string, int) {
	if m.updateAvailable == nil || m.updateAvailable.Latest == m.dismissedUpdate {
		return "", 0
	}
	info := m.updateAvailable
	text := fmt.Sprintf("✨ Update available: %s → %s   ·   run: nimcode update   ·   alt+u dismiss", info.Current, info.Latest)
	if info.URL != "" {
		text += "   ·   " + info.URL
	}
	return m.styles.Warn.Width(m.width).Render(truncate(text, m.width-2)), 1
}

// updateNotice renders the dismissable update strip when a newer release is
// known. It is hidden once dismissed for that version.
func (m *Model) updateNotice() (string, int) {
	if m.updateAvailable == nil || m.updateAvailable.Latest == m.dismissedUpdate {
		return "", 0
	}
	info := m.updateAvailable
	text := fmt.Sprintf("✨ Update available: %s → %s   ·   run: nimcode update   ·   alt+u dismiss", info.Current, info.Latest)
	if info.URL != "" {
		text += "   ·   " + info.URL
	}
	return m.styles.Warn.Width(m.width).Render(truncate(text, m.width-2)), 1
}

func (m *Model) suggestionHeight() int {
	if !m.suggestOpen {
		return 0
	}
	n := len(m.suggestList)
	if n > 6 {
		n = 6
	}
	return n
}

func (m *Model) suggestionView() string {
	max := len(m.suggestList)
	if max > 6 {
		max = 6
	}
	lines := make([]string, 0, max)
	for i := 0; i < max; i++ {
		it := m.suggestList[i]
		line := truncate(fmt.Sprintf("%-26s %s", it.value, it.description), m.width-4)
		if i == m.suggestIndex {
			lines = append(lines, m.styles.PaletteSel.Render(" "+line))
		} else {
			lines = append(lines, m.styles.Muted.Render(" "+line))
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) sidebarWidth() int {
	if !m.sidebarOn {
		return 0
	}
	return clamp(m.width*20/100, 24, 38)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (m *Model) toggleSidebar() {
	m.sidebarOn = !m.sidebarOn
	m.layout()
	m.renderItems()
}

// headerView renders the brand line.
func (m *Model) headerView() string {
	t := m.theme
	tabStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent2)).Bold(true).Padding(0, 1)
	if t.Surface != "" {
		tabStyle = tabStyle.Background(color(t.Surface))
	}
	tab := tabStyle.Render("◆ NimCode")
	newAction := "  " + lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent)).Render("+ New")
	newX := lipgloss.Width(tab) + 2
	m.addHotspot("header-new", newX, 0, newX+len("+ New"), 1, func() tea.Cmd { m.createSession(); return nil })

	ws := ""
	if m.app.WS != nil {
		ws = "  " + shortPath(m.app.WS.Root)
	}
	if m.app.Session != nil {
		ws += "  ·  " + m.app.Session.Alias
	}
	conn := "ready"
	dot := "●"
	if m.streaming {
		conn = m.state
		dot = "◉"
	} else if m.lastError {
		conn = "error"
		dot = "✗"
	} else if m.approval != nil {
		conn = "approval"
		dot = "⏸"
	}
	ctrl := m.styles.Muted.Render("─  ") + m.styles.Accent.Render("□") + m.styles.Muted.Render("  ") + m.styles.ToolFail.Render("×")
	model := m.app.Cfg.Model + " · " + m.app.Cfg.Provider
	status := dot + " " + conn

	widthOf := func(x string) int { return lipgloss.Width(x) }
	fixed := func() int { return widthOf(tab) + widthOf(newAction) + widthOf(ws) + widthOf(ctrl) + 2 }
	// Degrade: workspace/session, then the New action, then the model name.
	if m.width-fixed() < widthOf(status)+8 {
		ws = ""
	}
	if m.width-fixed() < widthOf(status)+8 {
		newAction = ""
	}
	avail := m.width - fixed() - widthOf(status) - 1
	if avail < 0 {
		avail = 0
	}
	if widthOf(model) > avail {
		model = truncate(model, avail)
	}
	middle := ""
	if model != "" {
		middle = m.styles.Meta.Render(model + " ")
	}
	middle += m.styles.ToolOK.Render(dot) + " " + m.styles.Meta.Render(conn)
	if m.lastError {
		middle = m.styles.ToolFail.Render(dot) + " " + m.styles.Meta.Render(conn)
	}
	left := tab + newAction + ws
	gap := m.width - widthOf(left) - widthOf(middle) - widthOf(ctrl) - 1
	if gap < 1 {
		gap = 1
	}
	boxX := m.width - 4
	quitX := m.width - 1
	m.addHotspot("header-sidebar", boxX, 0, boxX+1, 1, func() tea.Cmd { m.toggleSidebar(); return nil })
	m.addHotspot("header-quit", quitX, 0, quitX+1, 1, func() tea.Cmd { return tea.Quit })
	line := left + strings.Repeat(" ", gap) + middle + " " + ctrl
	if lipgloss.Width(line) > m.width {
		line = truncate(stripANSI(line), m.width)
	}
	return m.styles.Header.Width(m.width).Render(line)
}

func (m *Model) handlePanelKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q":
		m.panel = ""
	case "a":
		m.app.Perm.SetAuto(!m.app.Perm.Auto())
	case "t":
		m.nextTheme()
	case "b":
		m.toggleSidebar()
	case "m":
		m.cycleMode()
	}
	return nil
}

func (m *Model) composerView() string {
	style := m.styles.Composer.Width(m.width-8).Padding(0, 2)
	if m.focus == "conv" {
		style = style.BorderForeground(lipgloss.Color(m.theme.Border))
	}
	var hint string
	switch {
	case m.streaming:
		hint = m.activityText()
	case strings.HasPrefix(strings.TrimSpace(m.input.Value()), "/"):
		hint = m.commandHint()
	default:
		hint = "enter send · ctrl+j newline · tab complete/focus · / commands"
	}
	right := m.app.Cfg.Provider + " · " + m.app.Cfg.Model
	if v := m.input.Value(); v != "" {
		right += fmt.Sprintf(" · %d chars · %d lines", len([]rune(v)), strings.Count(v, "\n")+1)
	}
	// Bordered composer interior minus its two-column text inset.
	avail := m.width - 12
	if avail < 20 {
		avail = 20
	}
	right = truncate(right, avail/2)
	room := avail - lipgloss.Width(right) - 2
	if room < 8 {
		room = 8
	}
	max := m.width - 12
	if max < 20 {
		max = 20
	}
	footer := m.styles.Muted.Render(truncate(hint+meta, max))
	modelLine := m.styles.Muted.Render(m.app.Cfg.Provider+" · "+m.app.Cfg.Model) +
		m.styles.Muted.Render("   ·   ↵ send")
	return style.Render(m.input.View() + "\n" + footer + "\n" + modelLine)
}

// activityText describes what the agent is actually doing right now.
func (m *Model) activityText() string {
	label := m.state
	icon := m.spinner.View()
	if m.currentTool != "" {
		label = "running " + m.currentTool
		icon = "⚙"
	}
	if m.approval != nil {
		label = "awaiting approval"
		icon = "⏸"
	}
	elapsed := ""
	if m.runActive {
		elapsed = " · " + time.Since(m.runStart).Round(time.Second).String()
	}
	return icon + " " + label + elapsed + " · ctrl+c cancels"
}

// activityText describes what the agent is actually doing right now.
func (m *Model) activityText() string {
	elapsed := time.Duration(0)
	if m.runActive {
		elapsed = time.Since(m.runStart)
	}
	icon := m.spinner.View()
	label := ""
	switch {
	case m.approval != nil:
		icon, label = "⏸", "Awaiting approval"
	case m.currentTool != "":
		icon, label = "⚙", "Running tool: "+m.currentTool
	case m.state != "" && m.state != "idle" && m.state != "reasoning" && m.state != "done":
		label = m.state
	case m.reasoningTokens > 0 && m.runOut == 0:
		label = fmt.Sprintf("Thinking… ↓ %d reasoning tokens", m.reasoningTokens)
	case !m.lastEventAt.IsZero() && time.Since(m.lastEventAt) > 15*time.Second:
		label = fmt.Sprintf("Still waiting for the model… %s since the last event", time.Since(m.lastEventAt).Round(time.Second))
	case m.runOut > 0:
		label = fmt.Sprintf("Writing… ↓ %d tokens", m.runOut)
	default:
		verbs := []string{"Working", "Elucidating", "Coding", "Pondering", "Reasoning", "Cooking", "Analyzing", "Compiling thoughts"}
		label = verbs[int(elapsed/(2*time.Second))%len(verbs)] + "…"
	}
	parts := []string{elapsed.Round(time.Second).String()}
	switch {
	case m.runOut > 0:
		parts = append(parts, fmt.Sprintf("↓ %d tokens", m.runOut))
	case m.reasoningTokens > 0:
		parts = append(parts, fmt.Sprintf("%d reasoning tokens", m.reasoningTokens))
	default:
		parts = append(parts, "no tokens yet")
	}
	parts = append(parts, "esc to interrupt")
	return fmt.Sprintf("%s %s · %s", icon, label, strings.Join(parts, " · "))
}

// activityText describes what the agent is actually doing right now.
func (m *Model) activityText() string {
	elapsed := time.Duration(0)
	if m.runActive {
		elapsed = time.Since(m.runStart)
	}
	icon := m.spinner.View()
	label := ""
	switch {
	case m.approval != nil:
		icon, label = "⏸", "Awaiting approval"
	case m.currentTool != "":
		icon, label = "⚙", "Running tool: "+m.currentTool
	case m.state != "" && m.state != "idle" && m.state != "reasoning" && m.state != "done":
		label = m.state
	case m.reasoningTokens > 0 && m.runOut == 0:
		label = fmt.Sprintf("Thinking… ↓ %d reasoning tokens", m.reasoningTokens)
	case !m.lastEventAt.IsZero() && time.Since(m.lastEventAt) > 15*time.Second:
		label = fmt.Sprintf("Still waiting for the model… %s since the last event", time.Since(m.lastEventAt).Round(time.Second))
	case m.runOut > 0:
		label = fmt.Sprintf("Writing… ↓ %d tokens", m.runOut)
	default:
		verbs := []string{"Working", "Elucidating", "Coding", "Pondering", "Reasoning", "Cooking", "Analyzing", "Compiling thoughts"}
		label = verbs[int(elapsed/(2*time.Second))%len(verbs)] + "…"
	}
	parts := []string{elapsed.Round(time.Second).String()}
	switch {
	case m.runOut > 0:
		parts = append(parts, fmt.Sprintf("↓ %d tokens", m.runOut))
	case m.reasoningTokens > 0:
		parts = append(parts, fmt.Sprintf("%d reasoning tokens", m.reasoningTokens))
	default:
		parts = append(parts, "no tokens yet")
	}
	parts = append(parts, "esc to interrupt")
	return fmt.Sprintf("%s %s · %s", icon, label, strings.Join(parts, " · "))
}

// activityText describes what the agent is actually doing right now.
func (m *Model) activityText() string {
	elapsed := time.Duration(0)
	if m.runActive {
		elapsed = time.Since(m.runStart)
	}
	icon := m.spinner.View()
	label := ""
	switch {
	case m.approval != nil:
		icon, label = "⏸", "Awaiting approval"
	case m.currentTool != "":
		icon, label = "⚙", "Running tool: "+m.currentTool
	case m.state != "" && m.state != "idle" && m.state != "reasoning" && m.state != "done":
		label = m.state
	case m.reasoningTokens > 0 && m.runOut == 0:
		label = fmt.Sprintf("Thinking… ↓ %d reasoning tokens", m.reasoningTokens)
	case !m.lastEventAt.IsZero() && time.Since(m.lastEventAt) > 15*time.Second:
		label = fmt.Sprintf("Still waiting for the model… %s since the last event", time.Since(m.lastEventAt).Round(time.Second))
	case m.runOut > 0:
		label = fmt.Sprintf("Writing… ↓ %d tokens", m.runOut)
	default:
		verbs := []string{"Working", "Elucidating", "Coding", "Pondering", "Reasoning", "Cooking", "Analyzing", "Compiling thoughts"}
		label = verbs[int(elapsed/(2*time.Second))%len(verbs)] + "…"
	}
	parts := []string{elapsed.Round(time.Second).String()}
	switch {
	case m.runOut > 0:
		parts = append(parts, fmt.Sprintf("↓ %d tokens", m.runOut))
	case m.reasoningTokens > 0:
		parts = append(parts, fmt.Sprintf("%d reasoning tokens", m.reasoningTokens))
	default:
		parts = append(parts, "no tokens yet")
	}
	parts = append(parts, "esc to interrupt")
	return fmt.Sprintf("%s %s · %s", icon, label, strings.Join(parts, " · "))
}

func (m *Model) statusView() string {
	var left string
	switch {
	case m.streaming:
		elapsed := ""
		if m.runActive {
			elapsed = time.Since(m.runStart).Round(time.Second).String()
		}
		left = m.styles.Accent.Render("◉ Working") +
			m.styles.Meta.Render(fmt.Sprintf(" │ %s │ %d tools │ ctrl+c cancel", elapsed, m.runTools))
	case m.lastError:
		left = m.styles.ToolFail.Render("✗ Failed") + m.styles.Meta.Render(" │ "+m.state)
	default:
		left = m.styles.ToolOK.Render("● Ready") +
			m.styles.Meta.Render(" │ "+m.app.Cfg.Provider+" │ "+m.app.Cfg.Model+" │ ctrl+p commands")
	}
	right := shortPath(m.app.WS.Root)
	if m.gitBranch != "" {
		right = m.gitBranch + " │ " + right
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 2
	if gap < 1 {
		gap = 1
	}
	return m.styles.StatusBar.Width(m.width).Render(left + strings.Repeat(" ", gap) + m.styles.Muted.Render(right))
}

func shortPath(p string) string {
	parts := strings.Split(strings.TrimRight(p, "/"), "/")
	if len(parts) <= 2 {
		return p
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}

// sidebarView renders the information panel.
func (m *Model) sidebarView(width, height int) string {
	snap := m.app.Metrics.Snapshot()
	auto := "off"
	if m.app.Perm.Auto() {
		auto = "on"
	}
	lines := []string{
		m.styles.SideLabel.Render("MODEL"),
		m.val(m.app.Cfg.Model, width),
		m.styles.SideLabel.Render("PROVIDER"),
		m.val(m.app.Cfg.Provider, width),
		"",
		m.styles.SideLabel.Render("STATUS"),
		m.val(m.state, width),
		"",
		m.styles.SideLabel.Render("MODE"),
		m.val(modeLabel(m.app.Agent.GetMode())+"  auto-approve "+auto, width),
		"",
		m.styles.SideLabel.Render("MEMORY"),
		m.val(fmt.Sprintf("%d confirmed · %d proposed", m.memoryConfirmed, m.memoryProposed), width),
		"",
		m.styles.SideLabel.Render("TOKENS"),
		m.val(fmt.Sprintf("session in %d  out %d", m.usageIn, m.usageOut), width),
		m.val(func() string {
			if m.runActive {
				return fmt.Sprintf("run in %d  out %d", m.runIn, m.runOut)
			}
			return "run: idle"
		}(), width),
		m.styles.SideLabel.Render("CONTEXT"),
		m.val(contextUsage(snap.ContextTokens, snap.ContextBudget), width),
		contextGauge(m, snap.ContextTokens, snap.ContextBudget),
		"",
		m.styles.SideLabel.Render("SPEED"),
		m.val(fmt.Sprintf("ttft %s", snap.TTFT.Round(time.Millisecond)), width),
		m.val(fmt.Sprintf("%.1f tok/s", snap.TokensPerSec), width),
		"",
		m.styles.SideLabel.Render("SESSION"),
		m.val(time.Since(m.sessionStart).Round(time.Second).String(), width),
		"",
		m.styles.SideLabel.Render("WORKSPACE"),
		m.val(shortPath(m.app.WS.Root), width),
		m.val(func() string {
			if n, ok := m.app.IndexStats(); ok {
				return fmt.Sprintf("%d files indexed", n)
			}
			return "index unavailable"
		}(), width),
		m.styles.SideLabel.Render("GIT"),
		m.val(func() string {
			if m.gitBranch == "" {
				return "no repository"
			}
			return fmt.Sprintf("%s  %d modified", m.gitBranch, m.changed)
		}(), width),
		"",
		m.styles.SideLabel.Render("TOOLS"),
		m.val(fmt.Sprintf("%d ok · %d failed · %s", m.toolOK, m.toolFail, m.toolTime.Round(time.Millisecond)), width),
	}
	if m.reviewCount > 0 {
		lines = append(lines,
			m.styles.SideLabel.Render("REVIEW"),
			m.val(fmt.Sprintf("%d finding(s) · worst %s", m.reviewCount, m.reviewWorst), width),
		)
	}
	if len(m.activity) > 0 {
		lines = append(lines, "", m.styles.SideLabel.Render("ACTIVITY"))
		start := len(m.activity) - 4
		if start < 0 {
			start = 0
		}
		for _, act := range m.activity[start:] {
			lines = append(lines, m.val(act, width))
		}
	}
	if len(lines) > height {
		// Drop spacing before dropping information.
		compact := make([]string, 0, len(lines))
		for _, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			compact = append(compact, line)
		}
		lines = compact
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return m.styles.Sidebar.Height(height).Width(width - 4).Render(strings.Join(lines, "\n"))
}

func (m *Model) val(s string, width int) string {
	max := width - 6
	if max < 4 {
		max = 4
	}
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max-1]) + "…"
	}
	return m.styles.SideValue.Render(s)
}

// renderItems rebuilds the viewport content.
func (m *Model) renderItems() {
	atBottom := m.vp.AtBottom()
	var parts []string
	for i := range m.items {
		parts = append(parts, m.renderItem(i))
	}
	content := "\n" + strings.Join(parts, "\n\n")
	if strings.TrimSpace(content) == "" {
		content = m.welcome()
	}
	m.vp.SetContent(content)
	if atBottom || m.streaming {
		m.vp.GotoBottom()
	}
}

func (m *Model) welcome() string {
	lines := []string{
		m.styles.Brand.Render("NimCode") + m.styles.Muted.Render("  v"+versionString()),
		"",
		m.styles.Muted.Render("Intelligence. Engineering. Inside your terminal."),
		"",
		m.styles.Accent.Render("Getting started"),
		"  /help        commands and keys",
		"  /model       choose a model",
		"  /plan        read-only planning mode",
		"  /map         inspect the workspace",
		"",
		m.styles.Muted.Render("Type a request, or press ctrl+p for the command palette."),
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderItem(i int) string {
	it := m.items[i]
	w := m.vp.Width
	switch it.kind {
	case "user":
		block := m.styles.User.Width(w-4).Padding(0, 1).
			Background(surfaceColor(m.theme)).Render(it.text)
		return m.withBar(m.theme.User, "You", block)
	case "assistant":
		if it.text == "" {
			return ""
		}
		live := m.streaming && i == len(m.items)-1
		var body string
		if live {
			body = m.styles.Assistant.Width(w-4).Render(it.text) + m.styles.Accent.Render("▍")
		} else {
			body = renderMarkdown(it.text, w-4, m.theme.Glamour)
		}
		return m.withBar(m.theme.AssistantBar(), "NimCode", body)
	case "status":
		return m.styles.Accent.Render(m.spinner.View()+" ") + m.styles.Muted.Width(w).Render(m.activityText())
	case "status-done":
		return m.styles.Muted.Width(w).Render(it.text)
	case "notice":
		return m.styles.Notice.Width(w).Render(it.text)
	case "system":
		return m.styles.Muted.Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color(m.theme.Border)).Padding(0, 1).Width(w - 4).
			Render(m.styles.Accent.Bold(true).Render("system") + "\n" + it.text)
	case "error":
		return m.renderError(it.text, w)
	case "tool":
		return m.renderTool(it, w, i == m.selectedTool)
	case "review":
		return m.renderReview(it, w)
	case "verify":
		return m.styles.ToolCard.Width(w - 4).Render(it.text)
	case "compare":
		return m.renderComparison(it, w)
	}
	return it.text
}

func (m *Model) renderComparison(it chatItem, width int) string {
	var b strings.Builder
	b.WriteString(m.styles.Accent.Bold(true).Render("Model comparison") + " " + m.styles.Muted.Render(truncate(it.text, width-20)) + "\n")
	for _, r := range it.compares {
		head := m.styles.ToolName.Render(r.Model)
		if r.Err != nil {
			b.WriteString("\n" + head + " " + m.styles.ToolFail.Render("failed") + "\n")
			b.WriteString(m.styles.ToolFail.Width(width-6).Render("  "+r.Err.Error()) + "\n")
			continue
		}
		meta := fmt.Sprintf("%s · ttft %s · %d in / %d out · %d tool call(s)",
			r.Duration.Round(time.Millisecond), r.TTFT.Round(time.Millisecond), r.TokensIn, r.TokensOut, r.ToolCalls)
		b.WriteString("\n" + head + " " + m.styles.ToolMeta.Render(meta) + "\n")
		body := renderMarkdown(r.Text, width-6, m.theme.Glamour)
		if strings.TrimSpace(body) == "" {
			body = m.styles.Muted.Render("(empty response)")
		}
		b.WriteString(body + "\n")
	}
	if len(it.compares) == 0 {
		b.WriteString(m.styles.Muted.Render("no results") + "\n")
	}
	return m.styles.Palette.Width(width - 4).Render(strings.TrimRight(b.String(), "\n"))
}

// classifyError turns a raw failure into a title, cause, and action.
func classifyError(text string) (title, cause, action string) {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "401"), strings.Contains(low, "unauthorized"), strings.Contains(low, "api key"), strings.Contains(low, "authentication"):
		return "Authentication failed", text, "Check the provider API key and configuration (nimcode config)."
	case strings.Contains(low, "429"), strings.Contains(low, "rate limit"):
		return "Rate limited", text, "Wait and retry, or switch to a fallback model."
	case strings.Contains(low, "context") && (strings.Contains(low, "window") || strings.Contains(low, "length") || strings.Contains(low, "token")):
		return "Context limit reached", text, "Run /compact or lower context_budget."
	case strings.Contains(low, "timeout"), strings.Contains(low, "deadline"):
		return "Request timed out", text, "Retry, or check network and provider status."
	case strings.Contains(low, "no such host"), strings.Contains(low, "connection refused"), strings.Contains(low, "network"):
		return "Network error", text, "Check connectivity and the provider base URL."
	case strings.Contains(low, "404"), strings.Contains(low, "model not found"), strings.Contains(low, "unknown model"):
		return "Model or endpoint unavailable", text, "Check the model name and provider endpoint (/model)."
	default:
		return "Execution failed", text, "Inspect the details or retry the request."
	}
}

func (m *Model) renderError(text string, width int) string {
	title, cause, action := classifyError(text)
	var b strings.Builder
	b.WriteString(m.styles.Error.Bold(true).Render(title) + "\n\n")
	b.WriteString(m.styles.Muted.Render("Cause") + "\n")
	b.WriteString(m.styles.Assistant.Width(width-6).Render(truncate(cause, 400)) + "\n\n")
	b.WriteString(m.styles.Muted.Render("Suggested action") + "\n")
	b.WriteString(m.styles.Accent.Width(width - 6).Render(action))
	return m.styles.ToolCard.BorderForeground(lipgloss.Color(m.theme.Error)).Width(width - 4).Render(b.String())
}

func (m *Model) renderReview(it chatItem, width int) string {
	if it.report == nil {
		return it.text
	}
	rep := *it.report
	style := m.styles.Muted
	switch rep.Highest() {
	case review.Critical, review.High:
		style = m.styles.Error
	case review.Medium:
		style = m.styles.Warn
	}
	var lines []string
	lines = append(lines, m.styles.Accent.Bold(true).Render("REVIEW")+" "+
		m.styles.Muted.Render(fmt.Sprintf("%d file(s), +%d -%d", rep.Files, rep.Added, rep.Removed)))
	if len(rep.Findings) == 0 {
		lines = append(lines, m.styles.ToolOK.Render("  no findings"))
	}
	for _, f := range rep.Findings {
		sev := m.styles.Muted
		switch f.Severity {
		case review.Critical, review.High:
			sev = m.styles.Error
		case review.Medium:
			sev = m.styles.Warn
		case review.Low:
			sev = m.styles.Accent
		}
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		lines = append(lines, sev.Render(fmt.Sprintf("[%s] %s", strings.ToUpper(f.Severity.String()), f.Title))+
			m.styles.Muted.Render("  "+loc))
		if f.Detail != "" {
			lines = append(lines, m.styles.Muted.Width(width-4).Render("  "+f.Detail))
		}
		if f.Evidence != "" {
			lines = append(lines, m.styles.Muted.Width(width-4).Render("  > "+truncate(f.Evidence, 160)))
		}
	}
	if rep.Rejected > 0 {
		lines = append(lines, m.styles.Muted.Render(fmt.Sprintf("  %d model finding(s) rejected as unverifiable", rep.Rejected)))
	}
	return style.Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color(m.theme.Border)).
		Padding(0, 1).Width(width - 4).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderTool(it chatItem, width int, selected bool) string {
	name := "tool"
	if it.call != nil {
		name = it.call.Name
	}
	var meta []string
	if it.outcome != nil {
		if d := it.outcome.Result.Duration; d > 0 {
			meta = append(meta, d.Round(time.Millisecond).String())
		}
		if it.outcome.Result.ExitCode != nil {
			meta = append(meta, fmt.Sprintf("exit %d", *it.outcome.Result.ExitCode))
		}
	}
	icon := m.styles.ToolMeta.Render("◌")
	switch it.state {
	case "running":
		icon = m.styles.Accent.Render(m.spinner.View())
	case "awaiting":
		icon = m.styles.Warn.Render("⏸")
		meta = append(meta, "awaiting approval")
	case "ok":
		icon = m.styles.ToolOK.Render("✓")
	case "failed":
		icon = m.styles.ToolFail.Render("✗")
	case "denied":
		icon = m.styles.ToolFail.Render("⊘")
	}
	head := icon + " " + m.styles.ToolName.Render(name)
	if it.state == "running" {
		head = m.styles.Accent.Render("⚙") + " " + m.styles.ToolName.Render("Running tool: "+name)
	}
	if len(meta) > 0 {
		head += " " + m.styles.ToolMeta.Render("("+strings.Join(meta, ", ")+")")
	}

	var body []string
	body = append(body, head)
	if s := summarizeCall(it.call); s != "" {
		body = append(body, m.styles.ToolMeta.Render(s))
	}
	if it.outcome != nil {
		if it.outcome.Err != nil {
			body = append(body, m.styles.ToolFail.Width(width-6).Render(it.outcome.Err.Error()))
		}
		if it.outcome.Result.Diff != "" {
			body = append(body, m.renderDiff(it.outcome.Result.Diff, width-6, it.expanded))
		}
		out := strings.TrimSpace(it.outcome.Result.Output)
		if out != "" && (it.expanded || it.state != "ok" || len(out) < 200) {
			body = append(body, m.styles.Muted.Width(width-6).Render(stripANSI(limitLines(out, boolToInt(it.expanded, 200, 8)))))
		}
	}
	content := strings.Join(body, "\n")
	card := m.styles.ToolCard.Width(width - 4)
	if selected {
		card = card.BorderForeground(lipgloss.Color(m.theme.Accent))
	}
	return card.Render(content)
}

func boolToInt(b bool, yes, no int) int {
	if b {
		return yes
	}
	return no
}

func (m *Model) renderDiff(d string, width int, expanded bool) string {
	max := 20
	if expanded {
		max = 200
	}
	lines := strings.Split(d, "\n")
	if len(lines) > max+1 {
		lines = append(lines[:max], fmt.Sprintf("… %d more diff lines (ctrl+o expands)", len(lines)-max))
	}
	var out []string
	for _, line := range lines {
		line = truncate(line, width)
		switch {
		case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---"):
			out = append(out, m.styles.DiffMeta.Render(line))
		case strings.HasPrefix(line, "+"):
			out = append(out, m.styles.DiffAdd.Render(line))
		case strings.HasPrefix(line, "-"):
			out = append(out, m.styles.DiffDel.Render(line))
		case strings.HasPrefix(line, "@@"):
			out = append(out, m.styles.DiffHunk.Render(line))
		default:
			out = append(out, m.styles.Muted.Render(line))
		}
	}
	return strings.Join(out, "\n")
}

func summarizeCall(c *tools.Call) string {
	if c == nil {
		return ""
	}
	var args map[string]any
	if json.Unmarshal([]byte(c.Arguments), &args) != nil {
		return truncate(c.Arguments, 120)
	}
	if v, ok := args["command"].(string); ok {
		return "$ " + truncate(v, 160)
	}
	if v, ok := args["path"].(string); ok {
		if p, ok := args["pattern"].(string); ok {
			return v + "  /" + truncate(p, 80) + "/"
		}
		return v
	}
	if v, ok := args["message"].(string); ok {
		return "\"" + truncate(v, 120) + "\""
	}
	if v, ok := args["name"].(string); ok {
		return v
	}
	if v, ok := args["checkpoint_id"].(string); ok {
		return v
	}
	return ""
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07`)

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, "") }

func limitLines(s string, n int) string {
	if n <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n… %d more lines", len(lines)-n)
}

// contextUsage never renders an invalid "used / 0" ratio.
func contextUsage(used, capacity int) string {
	switch {
	case capacity > 0:
		return fmt.Sprintf("%d / %d", used, capacity)
	case used > 0:
		return fmt.Sprintf("%d tokens", used)
	default:
		return "no usage yet"
	}
}

func contextGauge(m *Model, used, capacity int) string {
	if capacity <= 0 {
		return m.styles.Muted.Render("capacity unknown")
	}
	return m.styles.Accent.Render(gauge(float64(used)/float64(capacity)*100, 10))
}

func gauge(pct float64, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(pct/100*float64(width) + 0.5)
	if filled > width {
		filled = width
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + fmt.Sprintf(" %.0f%%", pct)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

func (m *Model) approvalView() string {
	req := m.approval
	var b strings.Builder
	b.WriteString(m.styles.Warn.Bold(true).Render("⚠ Approval required") + "\n\n")
	fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Render("tool:"), m.styles.ToolName.Render(req.Tool))
	fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Render("class:"), req.Class)
	if req.Summary != "" {
		fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Render("action:"), req.Summary)
	}
	if len(req.Paths) > 0 {
		fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Render("target:"), strings.Join(req.Paths, ", "))
	}
	if req.Command != "" {
		fmt.Fprintf(&b, "%s\n  %s\n", m.styles.SideLabel.Render("command:"), m.styles.Accent.Render("$ "+truncate(req.Command, 200)))
	}
	if req.Environment != "" {
		fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Render("environment:"), req.Environment)
	}
	if req.Consequences != "" {
		fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Render("consequences:"), m.styles.Warn.Render(req.Consequences))
	}
	if req.Destructive || req.Class == permissions.ClassDestructive {
		b.WriteString("\n" + m.styles.ToolFail.Bold(true).Render("This operation is destructive. Auto-approval does not apply.") + "\n")
	}
	b.WriteString("\n" + m.styles.ToolOK.Render("[a] allow once") + "   " +
		m.styles.Accent.Render("[s] allow for session") + "   " +
		m.styles.ToolFail.Render("[d] deny"))
	return m.styles.Approval.Render(b.String())
}

func (m *Model) confirmView() string {
	return m.styles.Approval.Render(
		m.styles.Warn.Bold(true).Render("Confirm") + "\n\n" +
			m.confirm.question + "\n\n" +
			m.styles.ToolOK.Render("[y] yes") + "   " + m.styles.ToolFail.Render("[n] no"))
}

// --- item helpers ---

func (m *Model) notice(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	m.items = append(m.items, chatItem{kind: "notice", text: text, at: time.Now()})
	m.renderItems()
}

func (m *Model) system(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	m.items = append(m.items, chatItem{kind: "system", text: text, at: time.Now()})
	m.renderItems()
}

func (m *Model) errored(text string) {
	m.items = append(m.items, chatItem{kind: "error", text: text, at: time.Now()})
	m.renderItems()
}

func (m *Model) setTheme(name string) bool {
	for _, th := range Themes {
		if th.Name == name {
			m.theme = th
			m.styles = NewStyles(th)
			m.spinner.Style = m.styles.Spinner
			m.input.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(lipgloss.Color(th.Accent)).Bold(true)
			m.renderItems()
			return true
		}
	}
	return false
}
