package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nimcode/nimcode/internal/version"
)

// hotspot is a clickable screen region recorded during View.
type hotspot struct {
	x0, y0, x1, y1 int
	action         func() tea.Cmd
}

func (m *Model) addHotspot(x0, y0, x1, y1 int, action func() tea.Cmd) {
	m.hotspots = append(m.hotspots, hotspot{x0: x0, y0: y0, x1: x1, y1: y1, action: action})
}

// leftNavWidth is the fixed navigation column, hidden on narrow terminals.
func (m *Model) leftNavWidth() int {
	if m.width < 100 {
		return 0
	}
	return 22
}

// leftNavView renders the branded navigation column.
func (m *Model) leftNavView(width, height, top int) string {
	t := m.theme
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent))
	active := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent2)).
		Background(lipgloss.Color("#1A1030")).Bold(true).Padding(0, 1)
	idle := lipgloss.NewStyle().Foreground(lipgloss.Color(t.FG)).Padding(0, 1)

	lines := []string{
		"",
		"  " + accent.Render("◆  N"),
		"  " + m.styles.Brand.Render("NimCode"),
		"  " + m.styles.Muted.Render("Code. Command. Create."),
		"",
	}
	items := []struct{ label, cmd string }{
		{"⌂  Home", ""},
		{"›_  Commands", "palette"},
		{"⚒  Tools", "/tools"},
		{"⚙  Settings", "/permissions"},
		{"ⓘ  About", "/about"},
	}
	navStart := len(lines)
	for i := range items {
		style := idle
		if i == 0 {
			style = active
		}
		lines = append(lines, style.Width(width-4).Render(items[i].label))
	}
	for i := range items {
		cmd := items[i].cmd
		m.addHotspot(0, top+navStart+i, width, top+navStart+i+1, func() tea.Cmd {
			switch cmd {
			case "":
				m.vp.GotoTop()
				m.statusMsg = "home"
				return nil
			case "palette":
				m.palette.open = true
				m.palette.query = ""
				m.palette.selected = 0
				return nil
			default:
				return m.executeSlash(cmd)
			}
		})
	}
	waveFrames := []string{"▁▃▅▇▅▃▁ ▂▄▆█▆▄▂", "▂▄▆█▆▄▂ ▁▃▅▇▅▃▁", "▃▅▇█▇▅▃ ▂▄▆█▆▄", "▂▄▆█▆▄▂ ▃▅▇█▇▅"}
	lines = append(lines, "", "",
		"  "+accent.Render(waveFrames[m.pulse%len(waveFrames)]),
		"",
		"  "+m.styles.Muted.Render("\"Build faster."),
		"  "+m.styles.Muted.Render("Think deeper.\""),
		"  "+m.styles.Muted.Render("— NimCode"),
	)
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lipgloss.NewStyle().Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

// welcomeArt is an atmospheric moon-and-samurai scene drawn with block glyphs.
var welcomeArt = []string{
	`    ✦            ▄▄██████▄▄            ✦`,
	`  ▄▄▄▄▄▄▄▄▄▄▄▄▄██████████████▄▄▄▄▄▄▄▄▄▄▄▄`,
	`              ▀████████████████▀`,
	`      ▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄▄`,
	`                  ▄▄███▄▄`,
	`                 ██████████        ▄▄▄▄▄▄▄`,
	`                ▐██████████▌      █████████`,
	`                 ██████████        ▀█████▀`,
	`                ▄██████████▄`,
	`                 ▀███▀ ▀███▀`,
}

// dashboardView is the cinematic welcome page shown before a conversation.
func (m *Model) dashboardView(width, height, top, leftW int) string {
	t := m.theme
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent)).Bold(true)
	var lines []string
	add := func(s string) { lines = append(lines, s) }

	if height >= 30 && width >= 50 {
		for _, a := range welcomeArt {
			line := a
			// Stars twinkle on alternating animation frames.
			if m.pulse%2 == 1 {
				line = strings.ReplaceAll(line, "✦", "✧")
			}
			add("  " + m.styles.Accent.Render(strings.TrimRight(line, " ")))
		}
		add("")
	}
	dot := "●"
	if m.pulse%2 == 0 {
		dot = "◉"
	}
	add("  " + m.styles.ToolOK.Render(dot) + " " + accent.Render("v"+version.Version) + m.styles.Muted.Render("  │  Ready"))
	add("")
	add("  " + m.styles.Brand.Render("Nim") + accent.Render("Code"))
	add("  " + m.styles.Assistant.Render("The Modern, Powerful CLI for Nim Developers."))
	add("  " + m.styles.Muted.Render("Run commands. Manage your projects. Supercharge your workflow."))
	add("")

	cards := []struct{ cmd, label string }{
		{"/help", "Get started"},
		{"/projects", "View projects"},
		{"/tools", "Explore tools"},
		{"/run", "Run anything"},
	}
	cardStyle := lipgloss.NewStyle().Foreground(lipgloss.Color(t.FG)).
		Background(lipgloss.Color("#14101F")).Padding(0, 1)
	cardW := width - 6
	if cardW < 20 {
		cardW = 20
	}
	cardStart := len(lines)
	for _, c := range cards {
		line := accent.Render(c.cmd) + "  " + m.styles.Muted.Render(c.label)
		add("  " + cardStyle.Width(cardW).Render(line))
	}
	for i := range cards {
		cmd := cards[i].cmd
		y := top + cardStart + i
		m.addHotspot(leftW+2, y, leftW+2+cardW+2, y+1, func() tea.Cmd { return m.executeSlash(cmd) })
	}
	for len(lines) < height {
		add("")
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lipgloss.NewStyle().Width(width).Height(height).Render(strings.Join(lines, "\n"))
}

// handleHotspot dispatches a left click to a recorded region.
func (m *Model) handleHotspot(x, y int) (tea.Cmd, bool) {
	for i := len(m.hotspots) - 1; i >= 0; i-- {
		h := m.hotspots[i]
		if x >= h.x0 && x < h.x1 && y >= h.y0 && y < h.y1 {
			if h.action == nil {
				return nil, true
			}
			return h.action(), true
		}
	}
	return nil, false
}
