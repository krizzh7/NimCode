package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nimcode/nimcode/internal/version"
)

// hotspot is a clickable screen region recorded during View.
type hotspot struct {
	id             string
	x0, y0, x1, y1 int
	action         func() tea.Cmd
}

func (m *Model) addHotspot(id string, x0, y0, x1, y1 int, action func() tea.Cmd) {
	m.hotspots = append(m.hotspots, hotspot{id: id, x0: x0, y0: y0, x1: x1, y1: y1, action: action})
}

// leftNavWidth is the fixed navigation column, hidden on narrow terminals.
func (m *Model) leftNavWidth() int {
	if m.width < 100 {
		return 0
	}
	return clamp(m.width*24/100, 18, 30)
}

// leftNavView renders the branded navigation column.
func (m *Model) leftNavView(width, height, top int) string {
	t := m.theme
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent))
	active := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent2)).
		Background(lipgloss.Color("#1A1030")).Bold(true).Padding(0, 1)
	hover := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent2)).
		Background(lipgloss.Color("#241640")).Padding(0, 1)
	idle := lipgloss.NewStyle().Foreground(lipgloss.Color(t.FG)).Padding(0, 1)

	mark := []string{
		`███╗   ██╗`,
		`████╗  ██║`,
		`██╔██╗ ██║`,
		`██║╚██╗██║`,
		`██║ ╚████║`,
		`╚═╝  ╚═══╝`,
	}
	lines := []string{""}
	for _, line := range mark {
		lines = append(lines, "  "+accent.Render(line))
	}
	lines = append(lines,
		"  "+m.styles.Brand.Render("NimCode"),
		"  "+m.styles.Muted.Render("Code. Command. Create."),
		"",
	)
	items := []struct{ id, label, cmd string }{
		{"home", "⌂  Home", ""},
		{"commands", "›_  Commands", "palette"},
		{"tools", "⚒  Tools", "/tools"},
		{"sessions", "◈  Sessions", "picker"},
		{"settings", "⚙  Settings", "settings"},
		{"about", "ⓘ  About", "about"},
	}
	navStart := len(lines)
	for i := range items {
		style := idle
		if m.hoverID == "nav-"+items[i].id {
			style = hover
		} else if i == 0 && m.panel == "" {
			style = active
		}
		lines = append(lines, style.Width(width-4).Render(items[i].label))
	}
	for i := range items {
		item := items[i]
		m.addHotspot("nav-"+item.id, 0, top+navStart+i, width, top+navStart+i+1, func() tea.Cmd {
			switch item.cmd {
			case "":
				m.panel = ""
				m.vp.GotoTop()
				m.statusMsg = "home"
				return nil
			case "picker":
				m.openSessionPicker()
				return nil
			case "palette":
				m.palette.open = true
				m.palette.query = ""
				m.palette.selected = 0
				return nil
			case "settings", "about":
				m.panel = item.cmd
				return nil
			default:
				return m.executeSlash(item.cmd)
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
	return lipgloss.NewStyle().Width(width).Height(height).
		Background(surfaceColor(m.theme)).Render(strings.Join(lines, "\n"))
}

func surfaceColor(t Theme) lipgloss.Color {
	if t.Surface != "" {
		return color(t.Surface)
	}
	return color(t.BG)
}

// welcomeArt is an atmospheric moon-and-samurai scene drawn with block glyphs.
var welcomeArt = []string{
	`   ✦      ███╗   ██╗`,
	`          ████╗  ██║`,
	`          ██╔██╗ ██║`,
	`          ██║╚██╗██║`,
	`          ██║ ╚████║`,
	`          ╚═╝  ╚═══╝      ✦`,
}

// dashboardView is the cinematic welcome page shown before a conversation.
func (m *Model) dashboardView(width, height, top, leftW int) string {
	t := m.theme
	accent := lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent)).Bold(true)
	var lines []string
	add := func(s string) { lines = append(lines, s) }

	if height >= 16 && width >= 30 {
		for _, a := range welcomeArt {
			line := a
			// Stars twinkle on alternating animation frames.
			if m.pulse%2 == 1 {
				line = strings.ReplaceAll(line, "✦", "✧")
			}
			add("  " + m.styles.Accent.Render(strings.TrimRight(line, " ")))
		}
		prompt := "❯_"
		if m.pulse%2 == 1 {
			prompt = "❯▊"
		}
		add("  " + m.styles.Accent.Render(prompt) + " " + m.styles.ToolOK.Render("●") + " " + m.styles.Muted.Render("NVIDIA NIM · default provider"))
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
	add("  " + m.styles.Muted.Render("Code. Command. Create."))
	if height >= 24 {
		add("  " + m.styles.Muted.Render("model: "+m.app.Cfg.Model+"   ·   workspace: "+shortPath(m.app.WS.Root)))
		add("  " + m.styles.Muted.Render("tips: /help · ctrl+p commands · ctrl+o tools · @ files"))
	}
	add("")

	// Vertically center the composition when there is room. Padding is added
	// before the cards so recorded hotspot rows stay correct.
	if height > len(lines)+4 {
		pad := (height - (len(lines) + 4)) / 2
		for i := 0; i < pad; i++ {
			add("")
		}
	}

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
	for i := range cards {
		cs := cardStyle
		if m.hoverID == "card-"+cards[i].cmd {
			cs = cs.Background(lipgloss.Color("#241640"))
		}
		line := accent.Render(cards[i].cmd) + "  " + m.styles.Muted.Render(cards[i].label)
		add("  " + cs.Width(cardW).Render(line))
	}
	for i := range cards {
		c := cards[i]
		y := top + cardStart + i
		m.addHotspot("card-"+c.cmd, leftW+2, y, leftW+2+cardW+2, y+1, func() tea.Cmd { return m.executeSlash(c.cmd) })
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

// updateHover records which hotspot the pointer is over.
func (m *Model) updateHover(x, y int) {
	m.hoverID = ""
	for i := len(m.hotspots) - 1; i >= 0; i-- {
		h := m.hotspots[i]
		if x >= h.x0 && x < h.x1 && y >= h.y0 && y < h.y1 {
			m.hoverID = h.id
			return
		}
	}
}
