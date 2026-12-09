package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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

// overlayCentered splices only the modal's columns into each affected row so
// the content to its left and right stays intact. Cutting is ANSI-aware.
func overlayCentered(frame, modal string, width, height int) string {
	frameLines := strings.Split(frame, "\n")
	modalLines := strings.Split(modal, "\n")
	modalW := 0
	for _, ml := range modalLines {
		if w := ansi.StringWidth(ml); w > modalW {
			modalW = w
		}
	}
	if modalW > width {
		modalW = width
	}
	startRow := (height - len(modalLines)) / 2
	if startRow < 0 {
		startRow = 0
	}
	left := (width - modalW) / 2
	if left < 0 {
		left = 0
	}
	for i, ml := range modalLines {
		row := startRow + i
		if row >= height {
			break
		}
		for len(frameLines) <= row {
			frameLines = append(frameLines, "")
		}
		orig := frameLines[row]
		leftPart := ansi.Truncate(orig, left, "")
		if w := ansi.StringWidth(leftPart); w < left {
			leftPart += strings.Repeat(" ", left-w)
		}
		rightPart := ansi.TruncateLeft(orig, left+modalW, "")
		frameLines[row] = leftPart + ml + rightPart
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
		if p.index < len(p.list) {
			p.index++
		}
	case "a":
		m.pushModal(newModelForm(m))
	case "enter":
		if p.index >= len(p.list) {
			m.pushModal(newModelForm(m))
			return nil
		}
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

// refresh reloads the list after a model is added.
func (p *modelPicker) refresh(m *Model) {
	p.list = m.app.AvailableModels()
	p.index = 0
	for i, x := range p.list {
		if x == m.app.Cfg.Model {
			p.index = i
		}
	}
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
	b.WriteString(m.styles.Muted.Render(strings.Repeat("─", maxRows)) + "\n")
	addLine := "+ Add model (paste API key)"
	if p.index >= len(p.list) {
		b.WriteString(m.styles.PaletteSel.Render(addLine) + "\n")
	} else {
		b.WriteString(m.styles.Muted.Render(addLine) + "\n")
	}
	b.WriteString("\n" + m.styles.Muted.Render("↑/↓ move · enter select · a add · esc close"))
	return lipgloss.NewStyle().Width(w-6).Height(h-4).Padding(1, 2).
		Border(lipgloss.RoundedBorder()).BorderForeground(color(m.theme.Accent)).
		Background(surfaceColor(m.theme)).Render(strings.TrimRight(b.String(), "\n"))
}

// providerPreset is a known endpoint for the add form.
type providerPreset struct {
	ID      string
	Name    string
	BaseURL string
}

var providerPresets = []providerPreset{
	{"nvidia", "NVIDIA", "https://integrate.api.nvidia.com/v1"},
	{"openai", "OpenAI", "https://api.openai.com/v1"},
	{"anthropic", "Anthropic", "https://api.anthropic.com/v1"},
	{"openrouter", "OpenRouter", "https://openrouter.ai/api/v1"},
	{"groq", "Groq", "https://api.groq.com/openai/v1"},
	{"mistral", "Mistral", "https://api.mistral.ai/v1"},
	{"together", "Together", "https://api.together.xyz/v1"},
	{"gemini", "Google", "https://generativelanguage.googleapis.com/v1beta"},
	{"ollama", "Ollama/local", "http://127.0.0.1:11434/v1"},
	{"custom", "Custom", ""},
}

// modelForm collects a provider, key, model, and base URL.
type modelForm struct {
	providerIdx int
	field       int // 0 provider, 1 key, 2 model, 3 base URL
	key         string
	model       string
	baseURL     string
	showKey     bool
	detected    string
	err         string
}

func newModelForm(m *Model) *modelForm {
	f := &modelForm{}
	for i, pr := range providerPresets {
		if pr.ID == m.app.Cfg.Provider {
			f.providerIdx = i
		}
	}
	f.baseURL = providerPresets[f.providerIdx].BaseURL
	return f
}

// maskKey shows only the last four characters.
func maskKey(k string) string {
	if k == "" {
		return ""
	}
	if len(k) <= 4 {
		return strings.Repeat("•", len(k))
	}
	return strings.Repeat("•", len(k)-4) + k[len(k)-4:]
}

// detectProvider guesses a provider from a key prefix. It is only a hint.
func detectProvider(k string) (string, string) {
	switch {
	case strings.HasPrefix(k, "nvapi-"):
		return "nvidia", "Looks like an NVIDIA key"
	case strings.HasPrefix(k, "sk-ant-"):
		return "anthropic", "Looks like an Anthropic key"
	case strings.HasPrefix(k, "sk-or-"):
		return "openrouter", "Looks like an OpenRouter key"
	case strings.HasPrefix(k, "gsk_"):
		return "groq", "Looks like a Groq key"
	case strings.HasPrefix(k, "AIza"):
		return "gemini", "Looks like a Google key"
	case strings.HasPrefix(k, "sk-"):
		return "openai", "Looks like an OpenAI key"
	}
	return "", ""
}

func (f *modelForm) Update(m *Model, msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "esc":
		m.popModal()
	case "tab", "down":
		f.field = (f.field + 1) % 4
	case "shift+tab", "up":
		f.field = (f.field + 3) % 4
	case "left":
		if f.field == 0 {
			f.providerIdx = (f.providerIdx + len(providerPresets) - 1) % len(providerPresets)
			f.baseURL = providerPresets[f.providerIdx].BaseURL
		}
	case "right":
		if f.field == 0 {
			f.providerIdx = (f.providerIdx + 1) % len(providerPresets)
			f.baseURL = providerPresets[f.providerIdx].BaseURL
		}
	case "ctrl+r":
		f.showKey = !f.showKey
	case "backspace":
		switch f.field {
		case 1:
			if r := []rune(f.key); len(r) > 0 {
				f.key = string(r[:len(r)-1])
			}
		case 2:
			if r := []rune(f.model); len(r) > 0 {
				f.model = string(r[:len(r)-1])
			}
		case 3:
			if r := []rune(f.baseURL); len(r) > 0 {
				f.baseURL = string(r[:len(r)-1])
			}
		}
	case "enter":
		f.save(m)
	default:
		if len(msg.Runes) == 0 || msg.Alt {
			return nil
		}
		text := string(msg.Runes)
		switch f.field {
		case 1:
			f.key += text
			if id, label := detectProvider(f.key); id != "" {
				for i, pr := range providerPresets {
					if pr.ID == id {
						f.providerIdx = i
						if f.baseURL == "" || f.baseURL == providerPresets[f.providerIdx].BaseURL {
							f.baseURL = pr.BaseURL
						}
					}
				}
				f.detected = label
			}
		case 2:
			f.model += text
		case 3:
			f.baseURL += text
		}
	}
	return nil
}

func (f *modelForm) save(m *Model) {
	clean := func(s string) string {
		return strings.Trim(strings.TrimSpace(s), `"'`)
	}
	key := clean(f.key)
	model := clean(f.model)
	base := clean(f.baseURL)
	preset := providerPresets[f.providerIdx]
	if key == "" {
		f.err, f.field = "API key is required", 1
		return
	}
	if model == "" {
		f.err, f.field = "model name is required", 2
		return
	}
	if preset.ID == "custom" && base == "" {
		f.err, f.field = "Base URL is required for Custom", 3
		return
	}
	ref := "provider." + sanitizeRef(preset.ID) + "." + sanitizeRef(model)
	if err := m.app.Credentials.Put(ref, key); err != nil {
		f.err = err.Error()
		return
	}
	if err := m.app.SaveModelCredential(context.Background(), preset.ID, base, model, ref); err != nil {
		f.err = err.Error()
		return
	}
	m.popModal()
	if p, ok := m.modals[len(m.modals)-1].(*modelPicker); ok {
		p.refresh(m)
		for i, x := range p.list {
			if x == model {
				p.index = i
			}
		}
	}
	m.toast("Added " + model + " · enter to switch")
}

func sanitizeRef(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func (f *modelForm) View(m *Model, width, height int) string {
	w := width - 8
	if w > 76 {
		w = 76
	}
	if w < 60 {
		w = 60
	}
	if w > width {
		w = width
	}
	row := func(label, value string, active bool, hint string) string {
		style := lipgloss.NewStyle().Foreground(color(m.theme.FG))
		if active {
			style = style.Bold(true).Foreground(color(m.theme.Accent))
		}
		line := fmt.Sprintf("%-12s %s", label, value)
		if hint != "" {
			line += "  " + m.styles.Muted.Render(hint)
		}
		return style.Render(line)
	}
	preset := providerPresets[f.providerIdx]
	keyValue := maskKey(f.key)
	if f.showKey {
		keyValue = f.key
	}
	var b strings.Builder
	b.WriteString(m.styles.Accent.Bold(true).Render("Add model") + "\n\n")
	b.WriteString(row("Provider", "◂ "+preset.Name+" ▸", f.field == 0, "←/→ change") + "\n")
	b.WriteString(row("API key *", keyValue, f.field == 1, "ctrl+r show") + "\n")
	if f.detected != "" {
		b.WriteString(m.styles.ToolOK.Render("             "+f.detected) + "\n")
	}
	b.WriteString(row("Model name", f.model, f.field == 2, "optional hint") + "\n")
	b.WriteString(row("Base URL", f.baseURL, f.field == 3, "required for Custom") + "\n")
	if f.err != "" {
		b.WriteString("\n" + m.styles.ToolFail.Bold(true).Render(f.err) + "\n")
	}
	b.WriteString("\n" + m.styles.ToolOK.Render("[ Save ]") + "  " + m.styles.Muted.Render("[ Test & save unavailable ]") + "  " + m.styles.Muted.Render("[ Cancel ]") + "\n")
	b.WriteString("\n" + m.styles.Muted.Render("tab next · shift+tab prev · ctrl+r show key · enter save · esc cancel"))
	return lipgloss.NewStyle().Width(w-6).Padding(1, 2).
		Border(lipgloss.RoundedBorder()).BorderForeground(color(m.theme.Accent)).
		Background(surfaceColor(m.theme)).Render(strings.TrimRight(b.String(), "\n"))
}
