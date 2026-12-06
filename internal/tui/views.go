package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/nimcode/nimcode/internal/continuity"
	"github.com/nimcode/nimcode/internal/integration"
	"github.com/nimcode/nimcode/internal/sessions"
)

// integrationSnapshot is cached when the view opens or refreshes.
type integrationSnapshot struct {
	groupName    string
	groupStatus  string
	sessions     []sessions.Session
	members      []integration.Member
	messages     []integration.Message
	tasks        []integration.Task
	reservations []integration.Reservation
	activity     []integration.Activity
}

// continuitySnapshot is cached when the view opens or refreshes.
type continuitySnapshot struct {
	memory        *continuity.SessionMemory
	checkpoint    *continuity.Checkpoint
	interrupted   bool
	confirmed     int
	proposed      int
	contextTokens int
	contextBudget int
	restoreNote   string
}

// openIntegrationView switches to the integration view and refreshes it.
func (m *Model) openIntegrationView() {
	m.view = "integration"
	m.viewOffset = 0
	m.refreshIntegrationView()
}

// openContinuityView switches to the continuity view and refreshes it.
func (m *Model) openContinuityView() {
	m.view = "continuity"
	m.viewOffset = 0
	m.refreshContinuityView()
}

func (m *Model) refreshIntegrationView() {
	ctx := context.Background()
	var snap integrationSnapshot
	if g, err := m.app.CurrentIntegrationGroup(ctx); err == nil {
		snap.groupName, snap.groupStatus = g.Name, g.Status
		snap.members, _ = m.app.IntegrationMembers(ctx)
		snap.messages, _ = m.app.IntegrationMessages(ctx, 20)
		snap.tasks, _ = m.app.IntegrationTasks(ctx)
		snap.reservations, _ = m.app.IntegrationReservations(ctx)
		snap.activity, _ = m.app.IntegrationActivity(ctx, 10)
	}
	snap.sessions, _ = m.app.Sessions(ctx)
	m.intSnap = snap
}

func (m *Model) refreshContinuityView() {
	ctx := context.Background()
	snap := continuitySnapshot{restoreNote: m.contSnap.restoreNote}
	if cp, interrupted, err := m.app.RestoreContinuity(ctx); err == nil {
		snap.checkpoint, snap.interrupted = cp, interrupted
	}
	snap.memory, _ = m.app.CurrentSessionMemory(ctx)
	if m.app.Memory != nil {
		snap.confirmed, snap.proposed, _ = m.app.Memory.Counts(ctx)
	}
	metrics := m.app.Metrics.Snapshot()
	snap.contextTokens, snap.contextBudget = metrics.ContextTokens, metrics.ContextBudget
	m.contSnap = snap
}

// handleViewKey drives the dedicated views.
func (m *Model) handleViewKey(key string) {
	switch key {
	case "esc", "q":
		m.view = ""
	case "r":
		if m.view == "integration" {
			m.refreshIntegrationView()
		} else {
			m.refreshContinuityView()
		}
	case "up", "k":
		m.viewOffset--
	case "down", "j":
		m.viewOffset++
	case "pgup":
		m.viewOffset -= 10
	case "pgdown":
		m.viewOffset += 10
	case "home":
		m.viewOffset = 0
	case "i", "enter":
		m.view = ""
	}
	if m.viewOffset < 0 {
		m.viewOffset = 0
	}
}

func (m *Model) clampView(lines []string, height int) string {
	if m.viewOffset > len(lines)-1 {
		m.viewOffset = len(lines) - 1
	}
	if m.viewOffset < 0 {
		m.viewOffset = 0
	}
	end := m.viewOffset + height
	if end > len(lines) {
		end = len(lines)
	}
	return strings.Join(lines[m.viewOffset:end], "\n")
}

func (m *Model) integrationView(height int) string {
	s := m.intSnap
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	add("%s  %s", m.styles.Accent.Bold(true).Render("Integration"), m.styles.Muted.Render("esc back · r refresh · j/k scroll"))
	if s.groupName == "" {
		add("%s", m.styles.Muted.Render("No integration group selected. Use /integrate create <name> or /integrate use <group>."))
	} else {
		add("group: %s  status: %s", s.groupName, s.groupStatus)
	}
	section := func(title string, rows []string) {
		add("")
		add("%s", m.styles.SideLabel.Render(strings.ToUpper(title)))
		if len(rows) == 0 {
			add("  %s", m.styles.Muted.Render("none"))
		}
		for _, row := range rows {
			add("  %s", row)
		}
	}
	var sessRows []string
	for _, x := range s.sessions {
		mark := " "
		if m.app.Session != nil && x.ID == m.app.Session.ID {
			mark = "*"
		}
		sessRows = append(sessRows, fmt.Sprintf("%s %-12s %-9s %s", mark, x.Alias, x.Status, truncate(x.Title, 44)))
	}
	section("sessions", sessRows)
	var memberRows []string
	for _, mem := range s.members {
		memberRows = append(memberRows, fmt.Sprintf("%-12s %-10s %s", mem.Alias, mem.Role, mem.SessionID))
	}
	section("members", memberRows)
	var msgRows []string
	for _, msg := range s.messages {
		to := msg.To
		if to == "" {
			to = "all"
		}
		msgRows = append(msgRows, fmt.Sprintf("%s → %s [%s] %s", msg.From, to, msg.Kind, truncate(msg.Content, 60)))
	}
	section("messages", msgRows)
	var taskRows []string
	for _, task := range s.tasks {
		taskRows = append(taskRows, fmt.Sprintf("%-8s %-10s p%-3d %s", task.ID, task.Status, task.Priority, truncate(task.Title, 44)))
	}
	section("task board", taskRows)
	var reserveRows []string
	for _, r := range s.reservations {
		reserveRows = append(reserveRows, fmt.Sprintf("%-32s %-12s expires %s", r.Path, r.SessionID, r.ExpiresAt.Local().Format("15:04:05")))
	}
	section("file reservations", reserveRows)
	var actRows []string
	for _, a := range s.activity {
		actRows = append(actRows, fmt.Sprintf("%s %-12s %-9s %s", a.CreatedAt.Local().Format("15:04:05"), a.SessionID, a.Action, a.Path))
	}
	section("file activity", actRows)
	return m.clampView(lines, height)
}

func (m *Model) continuityView(height int) string {
	s := m.contSnap
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	add("%s  %s", m.styles.Accent.Bold(true).Render("Context & Continuity"), m.styles.Muted.Render("esc back · r refresh · j/k scroll"))
	add("session: %s", m.app.CurrentSession())
	add("context: %d/%d tokens  %s", s.contextTokens, s.contextBudget, gauge(pct(s.contextTokens, s.contextBudget), 10))
	if s.restoreNote != "" {
		add("last restore: %s", s.restoreNote)
	}
	section := func(title string, rows []string) {
		add("")
		add("%s", m.styles.SideLabel.Render(strings.ToUpper(title)))
		if len(rows) == 0 {
			add("  %s", m.styles.Muted.Render("none"))
		}
		for _, row := range rows {
			add("  %s", row)
		}
	}
	var cpRows []string
	if s.checkpoint == nil {
		cpRows = append(cpRows, "no checkpoint recorded")
	} else {
		cp := s.checkpoint
		cpRows = append(cpRows,
			fmt.Sprintf("v%d  %s  trust=%s", cp.Version, cp.TaskState, cp.Trust),
			"objective: "+truncate(cp.Objective, 70),
			"next: "+truncate(cp.NextAction, 70))
		if s.interrupted {
			cpRows = append(cpRows, m.styles.Warn.Render("interrupted work: review before acting; nothing re-runs automatically"))
		}
	}
	section("last checkpoint", cpRows)
	var memRows []string
	if s.memory != nil {
		memRows = append(memRows, "objective: "+truncate(s.memory.Objective, 70), "current: "+truncate(s.memory.CurrentTask, 70))
		if len(s.memory.Pending) > 0 {
			memRows = append(memRows, "pending: "+truncate(strings.Join(s.memory.Pending, ", "), 70))
		}
	}
	section("session memory", memRows)
	section("shared project memory", []string{fmt.Sprintf("%d confirmed · %d proposed (untrusted)", s.confirmed, s.proposed)})
	return m.clampView(lines, height)
}

func pct(a, b int) float64 {
	if b <= 0 {
		return 0
	}
	return float64(a) / float64(b) * 100
}
