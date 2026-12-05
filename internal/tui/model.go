// Package tui implements the NimCode terminal interface with Bubble Tea.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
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
	"github.com/nimcode/nimcode/internal/tools"
)

type chatItem struct {
	kind     string // user, assistant, notice, error, tool
	text     string
	call     *tools.Call
	outcome  *tools.Outcome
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

	history   []string
	histIdx   int
	browsing  bool
	sidebarOn bool
	palette   palette
	approval  *permissions.Request
	confirm   *confirmState
	statusMsg string

	usageIn, usageOut int
	gitBranch         string
	changed           int
	sessionStart      time.Time
}

type agentEventMsg agent.Event
type agentDoneMsg struct{ err error }
type gitInfoMsg struct {
	branch  string
	changed int
}
type tickMsg time.Time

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
	}
	m.vp = viewport.New(80, 20)
	m.vp.MouseWheelEnabled = true
	m.input = textarea.New()
	m.input.Placeholder = "Ask NimCode…  (/help for commands)"
	m.input.Prompt = "› "
	m.input.MaxHeight = 6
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

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		m.layout()
		m.renderItems()
		return m, nil

	case tickMsg:
		return m, tickCmd()

	case gitInfoMsg:
		m.gitBranch = msg.branch
		m.changed = msg.changed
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
		m.cancel = nil
		if m.state != "failed" && m.state != "cancelled" {
			m.state = "idle"
		}
		return m, m.gitInfoCmd()

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		if m.streaming {
			return m, cmd
		}
		return m, nil

	case tea.MouseMsg:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.palette.open {
		return m, m.handlePaletteKey(msg)
	}
	if m.approval != nil {
		return m, m.handleApprovalKey(msg)
	}
	if m.confirm != nil {
		return m, m.handleConfirmKey(msg)
	}

	switch msg.String() {
	case "ctrl+c":
		if m.streaming && m.cancel != nil {
			m.cancel()
			m.state = "cancelling"
			return m, nil
		}
		return m, tea.Quit
	case "ctrl+p":
		m.palette.open = true
		m.palette.query = ""
		m.palette.selected = 0
		return m, nil
	case "ctrl+b":
		m.toggleSidebar()
		return m, nil
	case "ctrl+o":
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
		return m, nil
	case "esc":
		m.statusMsg = ""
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
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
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
	m.assistantIdx = -1
	m.streaming = true
	m.lastError = false
	m.state = "reasoning"
	m.renderItems()
	m.vp.GotoBottom()

	events := make(chan agent.Event, 256)
	m.events = events
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	a := m.app
	go func() {
		defer close(events)
		_ = a.Send(ctx, raw, func(ev agent.Event) { events <- ev })
	}()
	return tea.Batch(waitForEvent(events), m.spinner.Tick)
}

func (m *Model) handleAgentEvent(ev agent.Event) tea.Cmd {
	switch ev.Kind {
	case agent.EventText:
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
			m.renderItems()
		}
	case agent.EventUsage:
		if ev.Usage != nil {
			m.usageIn += ev.Usage.InputTokens
			m.usageOut += ev.Usage.OutputTokens
		}
	case agent.EventState:
		m.state = string(ev.State)
	case agent.EventNotice:
		m.notice(ev.Text)
	case agent.EventError:
		m.lastError = true
		if ev.Err != nil {
			m.errored(ev.Err.Error())
		}
	case agent.EventDone:
		m.streaming = false
		m.cancel = nil
		m.state = string(ev.State)
		m.renderItems()
	}
	return waitForEvent(m.events)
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

// View implements tea.Model.
func (m *Model) View() string {
	if !m.ready {
		return "starting NimCode…\n"
	}
	header := m.headerView()
	main := m.vp.View()
	if sw := m.sidebarWidth(); sw > 0 {
		main = lipgloss.JoinHorizontal(lipgloss.Top, main, m.sidebarView(sw, m.vp.Height))
	}
	switch {
	case m.palette.open:
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.paletteView())
	case m.approval != nil:
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.approvalView())
	case m.confirm != nil:
		main = lipgloss.Place(m.width, m.vp.Height, lipgloss.Center, lipgloss.Center, m.confirmView())
	}
	composer := m.composerView()
	status := m.statusView()
	return lipgloss.JoinVertical(lipgloss.Left, header, main, composer, status)
}

func (m *Model) layout() {
	if !m.ready {
		return
	}
	sw := m.sidebarWidth()
	contentW := m.width - sw
	if contentW < 20 {
		contentW = 20
	}
	m.vp.Width = contentW
	m.input.SetWidth(m.width - 6)
	h := m.height - 1 - 1 - m.composerHeight()
	if h < 3 {
		h = 3
	}
	m.vp.Height = h
}

func (m *Model) composerHeight() int {
	lines := strings.Count(m.input.Value(), "\n") + 1
	if lines > 6 {
		lines = 6
	}
	return lines + 2 // border
}

func (m *Model) sidebarWidth() int {
	if !m.sidebarOn || m.width < 84 {
		return 0
	}
	w := 34
	if m.width < 110 {
		w = 28
	}
	return w
}

func (m *Model) toggleSidebar() {
	m.sidebarOn = !m.sidebarOn
	m.layout()
	m.renderItems()
}

// headerView renders the brand line.
func (m *Model) headerView() string {
	left := m.styles.Brand.Render("NimCode") + "  " + m.styles.Tagline.Render("Intelligence. Engineering. Inside your terminal.")
	conn := "ready"
	dot := m.styles.ToolOK.Render("●")
	if m.streaming {
		conn = m.state
		dot = m.styles.Accent.Render(m.spinner.View())
	} else if m.lastError {
		conn = "error"
		dot = m.styles.ToolFail.Render("●")
	} else if m.approval != nil {
		conn = "approval"
		dot = m.styles.Warn.Render("●")
	}
	right := m.styles.Meta.Render(m.app.Cfg.Model+" · "+m.app.Cfg.Provider+" ") + dot + " " + m.styles.Meta.Render(conn)
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 2
	if gap < 1 {
		gap = 1
	}
	line := left + strings.Repeat(" ", gap) + right
	return m.styles.Header.Width(m.width).Render(line)
}

func (m *Model) composerView() string {
	style := m.styles.Composer.Width(m.width - 4)
	if m.focus == "conv" {
		style = style.BorderForeground(lipgloss.Color(m.theme.Border))
	}
	return style.Render(m.input.View())
}

func (m *Model) statusView() string {
	state := m.state
	if m.streaming {
		state = m.spinner.View() + " " + state
	}
	left := m.styles.Accent.Render(" "+state+" ") + m.styles.Meta.Render("│ "+m.focus+" focus")
	ws := shortPath(m.app.WS.Root)
	right := ""
	if m.gitBranch != "" {
		right = m.gitBranch
		if m.changed > 0 {
			right += fmt.Sprintf(" ±%d", m.changed)
		}
		right += "  "
	}
	right += ws
	hints := "  ctrl+p commands · tab focus · /help"
	if m.width < 110 {
		hints = ""
	}
	line := left + m.styles.Meta.Render(hints)
	gap := m.width - lipgloss.Width(line) - lipgloss.Width(right) - 2
	if gap < 1 {
		gap = 1
	}
	return m.styles.StatusBar.Width(m.width).Render(line + strings.Repeat(" ", gap) + m.styles.Muted.Render(right))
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
	ctxPct := 0.0
	if snap.ContextBudget > 0 {
		ctxPct = float64(snap.ContextTokens) / float64(snap.ContextBudget) * 100
	}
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
		m.styles.SideLabel.Render("TOKENS"),
		m.val(fmt.Sprintf("in %d  out %d", m.usageIn, m.usageOut), width),
		m.styles.SideLabel.Render("CONTEXT"),
		m.val(fmt.Sprintf("%d/%d  %.0f%%", snap.ContextTokens, snap.ContextBudget, ctxPct), width),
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
		m.styles.SideLabel.Render("GIT"),
		m.val(func() string {
			if m.gitBranch == "" {
				return "no repository"
			}
			return fmt.Sprintf("%s  %d modified", m.gitBranch, m.changed)
		}(), width),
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
	content := strings.Join(parts, "\n\n")
	if content == "" {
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
		return m.styles.UserLabel.Render("you") + "\n" + m.styles.User.Width(w).Render(it.text)
	case "assistant":
		if it.text == "" {
			return ""
		}
		live := m.streaming && i == len(m.items)-1
		if live {
			return m.styles.Assistant.Width(w).Render(it.text) + m.styles.Accent.Render("▍")
		}
		return renderMarkdown(it.text, w-2, m.theme.Glamour)
	case "notice":
		return m.styles.Notice.Width(w).Render(it.text)
	case "error":
		return m.styles.Error.Width(w).Render("✗ " + it.text)
	case "tool":
		return m.renderTool(it, w)
	}
	return it.text
}

func (m *Model) renderTool(it chatItem, width int) string {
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
	return m.styles.ToolCard.Width(width - 4).Render(content)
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
