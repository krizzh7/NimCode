package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Modal owns keyboard input while it is on the stack. Agent events and ticks
// keep flowing to the model behind it, so a running request stays live.
type Modal interface {
	Update(m *Model, msg tea.KeyMsg) tea.Cmd
	View(m *Model, width, height int) string
}

func (m *Model) pushModal(md Modal) { m.modals = append(m.modals, md) }

func (m *Model) popModal() {
	if n := len(m.modals); n > 0 {
		m.modals = m.modals[:n-1]
	}
}

// overlayCentered splices modal lines over the frame, centered. The rows the
// modal covers are replaced (the modal is opaque); the rest of the app stays.
func overlayCentered(frame, modal string, width, height int) string {
	frameLines := strings.Split(frame, "\n")
	modalLines := strings.Split(modal, "\n")
	start := (height - len(modalLines)) / 2
	if start < 0 {
		start = 0
	}
	for i, ml := range modalLines {
		row := start + i
		if row >= height {
			break
		}
		for len(frameLines) <= row {
			frameLines = append(frameLines, "")
		}
		pad := (width - lipgloss.Width(ml)) / 2
		if pad < 0 {
			pad = 0
		}
		frameLines[row] = strings.Repeat(" ", pad) + ml
	}
	if len(frameLines) > height {
		frameLines = frameLines[:height]
	}
	return strings.Join(frameLines, "\n")
}

// modelPicker selects the active model.
type modelPicker struct {
	list  []string
	index int
}

// openModelPicker shows the model manager overlay.
func (m *Model) openModelPicker() {
	list := m.app.AvailableModels()
	idx := 0
	for i, x := range list {
		if x == m.app.Cfg.Model {
			idx = i
		}
	}
	m.pushModal(&modelPicker{list: list, index: idx})
}

func (p *modelPicker) Update(m *Model, msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc", "q":
		m.popModal()
	case "up", "k":
		if p.index > 0 {
			p.index--
		}
	case "down", "j":
		if p.index < len(p.list)-1 {
			p.index++
		}
	case "enter":
		if len(p.list) == 0 {
			m.popModal()
			return nil
		}
		name := p.list[p.index]
		m.popModal()
		ctx, cancel := m.bg()
		defer cancel()
		_, warn, err := m.app.SwitchModelValidated(ctx, name, false)
		if err != nil {
			m.toast(err.Error())
			return nil
		}
		if warn != "" {
			m.toast(warn)
		}
		m.toast("model: " + name)
	}
	return nil
}

func (p *modelPicker) View(m *Model, width, height int) string {
	w := width - 8
	if w > 72 {
		w = 72
	}
	if w < 40 {
		w = 40
	}
	h := height - 8
	if h > 22 {
		h = 22
	}
	if h < 10 {
		h = 10
	}
	var b strings.Builder
	b.WriteString(m.styles.Accent.Bold(true).Render("Models") + "\n")
	fmt.Fprintf(&b, "%s\n\n", m.styles.Muted.Render(m.app.Cfg.Provider+" · current "+m.app.Cfg.Model))
	maxRows := h - 6
	if maxRows < 3 {
		maxRows = 3
	}
	start := 0
	if len(p.list) > maxRows {
		start = p.index - maxRows/2
		if start < 0 {
			start = 0
		}
		if start+maxRows > len(p.list) {
			start = len(p.list) - maxRows
		}
	}
	end := start + maxRows
	if end > len(p.list) {
		end = len(p.list)
	}
	for i := start; i < end; i++ {
		mark := " "
		if p.list[i] == m.app.Cfg.Model {
			mark = "*"
		}
		line := fmt.Sprintf("%s %s", mark, p.list[i])
		if win := m.app.ModelContextWindow(p.list[i]); win > 0 {
			line += fmt.Sprintf("  (%d ctx)", win)
		}
		if i == p.index {
			b.WriteString(m.styles.PaletteSel.Render(line) + "\n")
		} else {
			b.WriteString(line + "\n")
		}
	}
	if len(p.list) == 0 {
		b.WriteString(m.styles.Muted.Render("no models available; /model add <name>") + "\n")
	}
	b.WriteString("\n" + m.styles.Muted.Render("↑/↓ select · enter switch · esc close"))
	return lipgloss.NewStyle().Width(w-6).Height(h-4).Padding(1, 2).
		Border(lipgloss.RoundedBorder()).BorderForeground(color(m.theme.Accent)).
		Background(surfaceColor(m.theme)).Render(strings.TrimRight(b.String(), "\n"))
}
