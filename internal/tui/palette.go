package tui

import (
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nimcode/nimcode/internal/agent"
)

type paletteItem struct {
	label  string
	detail string
	run    func(m *Model) tea.Cmd
}

type palette struct {
	open     bool
	query    string
	selected int
	items    []paletteItem
}

func newPalette() palette {
	p := palette{}
	p.items = []paletteItem{
		{"Switch model", "/model <name>", func(m *Model) tea.Cmd { m.prefill("/model "); return nil }},
		{"Switch provider", "/provider <name>", func(m *Model) tea.Cmd { m.prefill("/provider "); return nil }},
		{"Theme: Catppuccin Mocha", "default", func(m *Model) tea.Cmd { return m.executeSlash("/theme mocha") }},
		{"Theme: Tokyo Night", "", func(m *Model) tea.Cmd { return m.executeSlash("/theme tokyo") }},
		{"Theme: Monochrome", "", func(m *Model) tea.Cmd { return m.executeSlash("/theme mono") }},
		{"Toggle sidebar", "ctrl+b", func(m *Model) tea.Cmd { m.toggleSidebar(); return nil }},
		{"Plan mode", "read-only planning", func(m *Model) tea.Cmd { return m.executeSlash("/plan") }},
		{"Agent mode", "autonomous", func(m *Model) tea.Cmd { return m.executeSlash("/agent") }},
		{"Ask mode", "read-only Q&A", func(m *Model) tea.Cmd { return m.executeSlash("/ask") }},
		{"Review changes", "read-only review", func(m *Model) tea.Cmd { return m.executeSlash("/review") }},
		{"Toggle auto-approval", "", func(m *Model) tea.Cmd {
			m.app.Perm.SetAuto(!m.app.Perm.Auto())
			m.notice("auto-approval: " + onOff(m.app.Perm.Auto()))
			return nil
		}},
		{"View workspace changes", "/diff", func(m *Model) tea.Cmd { return m.executeSlash("/diff") }},
		{"Git status", "/git status", func(m *Model) tea.Cmd { return m.executeSlash("/git status") }},
		{"Workspace map", "/map", func(m *Model) tea.Cmd { return m.executeSlash("/map") }},
		{"Architecture: dependency view", "/deps [file]", func(m *Model) tea.Cmd { m.prefill("/deps "); return nil }},
		{"Context preview", "/context", func(m *Model) tea.Cmd { return m.executeSlash("/context") }},
		{"Session history", "/resume", func(m *Model) tea.Cmd { return m.executeSlash("/resume") }},
		{"Export conversation", "/export md", func(m *Model) tea.Cmd { return m.executeSlash("/export md") }},
		{"Clear conversation", "/clear", func(m *Model) tea.Cmd { return m.executeSlash("/clear") }},
		{"Recover failed task", "/recover", func(m *Model) tea.Cmd { return m.executeSlash("/recover") }},
		{"Run specialist team", "/team <task>", func(m *Model) tea.Cmd { m.prefill("/team "); return nil }},
		{"Verify and repair tests", "/verify fix", func(m *Model) tea.Cmd { return m.executeSlash("/verify fix") }},
		{"Project memory", "/memory", func(m *Model) tea.Cmd { return m.executeSlash("/memory") }},
		{"Compare models", "/compare <prompt>", func(m *Model) tea.Cmd { m.prefill("/compare "); return nil }},
		{"Usage statistics", "/stats", func(m *Model) tea.Cmd { return m.executeSlash("/stats") }},
		{"Configure permissions", "/permissions", func(m *Model) tea.Cmd { return m.executeSlash("/permissions") }},
		{"Keyboard shortcuts", "", func(m *Model) tea.Cmd { m.appendHelp(); return nil }},
		{"Quit", "/quit", func(m *Model) tea.Cmd { return tea.Quit }},
	}
	return p
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

// filtered returns items matching the query, best matches first.
func (p *palette) filtered() []paletteItem {
	q := strings.ToLower(strings.TrimSpace(p.query))
	if q == "" {
		return p.items
	}
	type scored struct {
		it    paletteItem
		score int
	}
	var hits []scored
	for _, it := range p.items {
		if s, ok := fuzzyScore(q, strings.ToLower(it.label)); ok {
			hits = append(hits, scored{it, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score < hits[j].score })
	out := make([]paletteItem, len(hits))
	for i, h := range hits {
		out[i] = h.it
	}
	return out
}

// fuzzyScore matches query characters in order. Lower is better.
func fuzzyScore(query, target string) (int, bool) {
	if i := strings.Index(target, query); i >= 0 {
		return i, true
	}
	pos := 0
	score := 0
	last := -1
	for _, r := range query {
		idx := strings.IndexRune(target[pos:], r)
		if idx < 0 {
			return 0, false
		}
		abs := pos + idx
		if last >= 0 {
			score += abs - last
		}
		last = abs
		pos = abs + 1
	}
	return score + 100, true
}

func (m *Model) prefill(s string) {
	m.input.SetValue(s)
	m.input.CursorEnd()
}

// handlePaletteKey processes keys while the palette is open.
func (m *Model) handlePaletteKey(msg tea.KeyMsg) tea.Cmd {
	items := m.palette.filtered()
	switch msg.String() {
	case "esc", "ctrl+p":
		m.palette.open = false
		return nil
	case "up", "ctrl+k":
		if m.palette.selected > 0 {
			m.palette.selected--
		}
	case "down", "ctrl+j":
		if m.palette.selected < len(items)-1 {
			m.palette.selected++
		}
	case "enter":
		if len(items) == 0 {
			return nil
		}
		it := items[m.palette.selected]
		m.palette.open = false
		return it.run(m)
	case "backspace":
		if m.palette.query != "" {
			r := []rune(m.palette.query)
			m.palette.query = string(r[:len(r)-1])
			m.palette.selected = 0
		}
	case "space":
		m.palette.query += " "
	default:
		if len(msg.Runes) > 0 && !msg.Alt {
			m.palette.query += string(msg.Runes)
			m.palette.selected = 0
		}
	}
	if n := len(m.palette.filtered()); m.palette.selected >= n && n > 0 {
		m.palette.selected = n - 1
	}
	return nil
}

func (m *Model) paletteView() string {
	items := m.palette.filtered()
	var b strings.Builder
	b.WriteString(m.styles.Accent.Bold(true).Render("Commands") + "\n")
	if m.palette.query != "" {
		b.WriteString(m.styles.Muted.Render("> "+m.palette.query) + "\n")
	} else {
		b.WriteString(m.styles.Muted.Render("> type to filter") + "\n")
	}
	b.WriteString("\n")
	max := 12
	for i, it := range items {
		if i >= max {
			b.WriteString(m.styles.Muted.Render("  …") + "\n")
			break
		}
		line := "  " + it.label
		if it.detail != "" {
			line += "  " + m.styles.Muted.Render(it.detail)
		}
		if i == m.palette.selected {
			b.WriteString(m.styles.PaletteSel.Render(" "+it.label+" ") + m.styles.Muted.Render(" "+it.detail) + "\n")
		} else {
			b.WriteString(line + "\n")
		}
	}
	if len(items) == 0 {
		b.WriteString(m.styles.Muted.Render("  no matching commands") + "\n")
	}
	b.WriteString("\n" + m.styles.Muted.Render("↑/↓ move · enter run · esc close"))
	return m.styles.Palette.Render(strings.TrimRight(b.String(), "\n"))
}

// modeLabel is used by the sidebar.
func modeLabel(m agent.Mode) string {
	switch m {
	case agent.ModePlan:
		return "plan"
	case agent.ModeAsk:
		return "ask"
	case agent.ModeReview:
		return "review"
	default:
		return "agent"
	}
}
