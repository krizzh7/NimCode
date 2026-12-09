package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Theme is a named terminal color palette.
type Theme struct {
	Name      string
	BG        string
	Surface   string
	FG        string
	Muted     string
	Accent    string
	Accent2   string
	Success   string
	Warn      string
	Error     string
	Border    string
	User      string
	Assistant string
	Tool      string
	Glamour   string
}

// Themes are the built-in palettes.
var Themes = []Theme{
	{
		Name: "navy", BG: "#0f1320", Surface: "#151b2b", FG: "#d6dbea", Muted: "#7a84a3",
		Accent: "#a78bfa", Accent2: "#8b5cf6", Success: "#4ade80", Warn: "#fbbf24",
		Error: "#f87171", Border: "#2a3350", User: "#a78bfa", Assistant: "#d6dbea",
		Tool: "#a78bfa", Glamour: "dracula",
	},
	{
		Name: "terminal", BG: "", Surface: "", FG: "15", Muted: "245", Accent: "15", Accent2: "250",
		Success: "10", Warn: "11", Error: "9", Border: "240", User: "15", Assistant: "15",
		Tool: "250", Glamour: "notty",
	},
	{
		Name: "light", BG: "#f5f5fa", Surface: "#ffffff", FG: "#1e1e2e", Muted: "#6c7086",
		Accent: "#7c3aed", Accent2: "#a78bfa", Success: "#16a34a", Warn: "#d97706",
		Error: "#dc2626", Border: "#cbd5e1", User: "#6d28d9", Assistant: "#1e1e2e",
		Tool: "#7c3aed", Glamour: "light",
	},
	{
		Name: "obsidian", BG: "#080810", Surface: "#141420", FG: "#E6E6F0", Muted: "#8B8BA7", Accent: "#793BFF",
		Accent2: "#A78BFA", Success: "#4ADE80", Warn: "#FBBF24", Error: "#F87171",
		Border: "#2A2A3D", User: "#A78BFA", Assistant: "#E6E6F0", Tool: "#A78BFA", Glamour: "dracula",
	},
	{
		Name: "mocha", BG: "#1e1e2e", Surface: "#181825", FG: "#cdd6f4", Muted: "#7f849c", Accent: "#89b4fa",
		Accent2: "#cba6f7", Success: "#a6e3a1", Warn: "#f9e2af", Error: "#f38ba8",
		Border: "#45475a", User: "#89b4fa", Assistant: "#cdd6f4", Tool: "#94e2d5", Glamour: "dark",
	},
	{
		Name: "tokyo", BG: "#1a1b26", Surface: "#1f2335", FG: "#c0caf5", Muted: "#565f89", Accent: "#7aa2f7",
		Accent2: "#bb9af7", Success: "#9ece6a", Warn: "#e0af68", Error: "#f7768e",
		Border: "#3b4261", User: "#7dcfff", Assistant: "#c0caf5", Tool: "#73daca", Glamour: "dracula",
	},
	{
		Name: "mono", BG: "", Surface: "", FG: "15", Muted: "245", Accent: "15", Accent2: "250",
		Success: "10", Warn: "11", Error: "9", Border: "240", User: "15", Assistant: "15",
		Tool: "250", Glamour: "notty",
	},
}

// ThemeByName returns a theme, defaulting to Catppuccin Mocha.
func ThemeByName(name string) Theme {
	for _, t := range Themes {
		if t.Name == name {
			return t
		}
	}
	return Themes[0]
}

// bgStyle starts a style with the theme background when one is defined.
// AssistantBar is the color of the assistant turn's left bar.
func (t Theme) AssistantBar() string {
	switch t.Name {
	case "navy":
		return "#2dd4bf"
	case "light":
		return "#0d9488"
	case "mono", "terminal":
		return "14"
	default:
		return t.Tool
	}
}

func bgStyle(t Theme) lipgloss.Style {
	st := lipgloss.NewStyle()
	if t.BG != "" {
		st = st.Background(color(t.BG))
	}
	return st
}

// surfaceStyle uses the elevated panel color so regions are visually layered
// against the terminal backdrop instead of a single flat black.
func surfaceStyle(t Theme) lipgloss.Style {
	c := t.Surface
	if c == "" {
		c = t.BG
	}
	st := lipgloss.NewStyle()
	if c != "" {
		st = st.Background(color(c))
	}
	return st
}

func color(c string) lipgloss.Color {
	if c == "" {
		return lipgloss.Color("0")
	}
	return lipgloss.Color(c)
}

// Styles holds the lipgloss styles derived from a theme.
type Styles struct {
	Theme      Theme
	Header     lipgloss.Style
	Brand      lipgloss.Style
	Tagline    lipgloss.Style
	Meta       lipgloss.Style
	Sidebar    lipgloss.Style
	SideLabel  lipgloss.Style
	SideValue  lipgloss.Style
	StatusBar  lipgloss.Style
	StatusKey  lipgloss.Style
	User       lipgloss.Style
	UserLabel  lipgloss.Style
	Assistant  lipgloss.Style
	Notice     lipgloss.Style
	Error      lipgloss.Style
	ToolCard   lipgloss.Style
	ToolName   lipgloss.Style
	ToolOK     lipgloss.Style
	ToolFail   lipgloss.Style
	ToolMeta   lipgloss.Style
	DiffAdd    lipgloss.Style
	DiffDel    lipgloss.Style
	DiffHunk   lipgloss.Style
	DiffMeta   lipgloss.Style
	Composer   lipgloss.Style
	Palette    lipgloss.Style
	PaletteSel lipgloss.Style
	PaletteKey lipgloss.Style
	Approval   lipgloss.Style
	Warn       lipgloss.Style
	Accent     lipgloss.Style
	Muted      lipgloss.Style
	Spinner    lipgloss.Style
}

// NewStyles builds the style set for a theme.
func NewStyles(t Theme) Styles {
	s := Styles{Theme: t}
	s.Header = surfaceStyle(t).Foreground(color(t.FG))
	s.Brand = lipgloss.NewStyle().Foreground(color(t.Accent)).Bold(true)
	s.Tagline = lipgloss.NewStyle().Foreground(color(t.Muted)).Italic(true)
	s.Meta = lipgloss.NewStyle().Foreground(color(t.Muted))
	s.Sidebar = surfaceStyle(t).Border(lipgloss.RoundedBorder(), false, false, false, true).
		BorderForeground(color(t.Border)).Padding(0, 1)
	s.SideLabel = lipgloss.NewStyle().Foreground(color(t.Muted))
	s.SideValue = lipgloss.NewStyle().Foreground(color(t.FG))
	s.StatusBar = surfaceStyle(t).Foreground(color(t.Muted))
	s.StatusKey = lipgloss.NewStyle().Foreground(color(t.Accent))
	s.UserLabel = lipgloss.NewStyle().Foreground(color(t.User)).Bold(true)
	s.User = lipgloss.NewStyle().Foreground(color(t.FG))
	s.Assistant = lipgloss.NewStyle().Foreground(color(t.Assistant))
	s.Notice = lipgloss.NewStyle().Foreground(color(t.Muted)).Italic(true)
	s.Error = lipgloss.NewStyle().Foreground(color(t.Error))
	s.ToolCard = surfaceStyle(t).Border(lipgloss.RoundedBorder()).BorderForeground(color(t.Border)).Padding(0, 1)
	s.ToolName = lipgloss.NewStyle().Foreground(color(t.Tool)).Bold(true)
	s.ToolOK = lipgloss.NewStyle().Foreground(color(t.Success))
	s.ToolFail = lipgloss.NewStyle().Foreground(color(t.Error))
	s.ToolMeta = lipgloss.NewStyle().Foreground(color(t.Muted))
	s.DiffAdd = lipgloss.NewStyle().Foreground(color(t.Success))
	s.DiffDel = lipgloss.NewStyle().Foreground(color(t.Error))
	s.DiffHunk = lipgloss.NewStyle().Foreground(color(t.Accent2))
	s.DiffMeta = lipgloss.NewStyle().Foreground(color(t.Muted))
	s.Composer = surfaceStyle(t).Border(lipgloss.RoundedBorder()).BorderForeground(color(t.Accent)).Padding(0, 1)
	s.Palette = surfaceStyle(t).Border(lipgloss.RoundedBorder()).BorderForeground(color(t.Accent)).
		Padding(1, 2).Width(64)
	s.PaletteSel = lipgloss.NewStyle().Foreground(color(t.BG)).Background(color(t.Accent)).Bold(true)
	s.PaletteKey = lipgloss.NewStyle().Foreground(color(t.Muted))
	s.Approval = surfaceStyle(t).Border(lipgloss.DoubleBorder()).BorderForeground(color(t.Warn)).Padding(1, 2)
	s.Warn = lipgloss.NewStyle().Foreground(color(t.Warn))
	s.Accent = lipgloss.NewStyle().Foreground(color(t.Accent))
	s.Muted = lipgloss.NewStyle().Foreground(color(t.Muted))
	s.Spinner = lipgloss.NewStyle().Foreground(color(t.Accent))
	return s
}

// ansiBackground returns a truecolor background escape for a hex color, or ""
// when the value is not a hex color (for example an ANSI index).
func ansiBackground(hexColor string) string {
	if !strings.HasPrefix(hexColor, "#") || len(hexColor) != 7 {
		return ""
	}
	var r, g, b int
	if _, err := fmt.Sscanf(hexColor, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return ""
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}
