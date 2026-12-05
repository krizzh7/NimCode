package tui

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/nimcode/nimcode/internal/version"
)

// panelView renders full-screen Settings or About panels.
func (m *Model) panelView() string {
	var b strings.Builder
	width := 72
	line := func(label, value string) {
		fmt.Fprintf(&b, "%s %s\n", m.styles.SideLabel.Width(16).Render(label), m.styles.SideValue.Render(value))
	}
	switch m.panel {
	case "settings":
		b.WriteString(m.styles.Accent.Bold(true).Render("Settings") + "\n\n")
		line("theme", m.theme.Name)
		line("mode", modeLabel(m.app.Agent.GetMode()))
		line("auto-approve", onOff(m.app.Perm.Auto()))
		line("sidebar", onOff(m.sidebarOn))
		line("model", m.app.Cfg.Model)
		line("provider", m.app.Cfg.Provider)
		line("max steps", budget(m.app.Cfg.MaxSteps))
		line("context budget", budget(m.app.Cfg.ContextBudget))
		line("history budget", budget(m.app.Cfg.HistoryBudget))
		line("reviewer model", orDefault(m.app.Cfg.ReviewerModel))
		line("workspace", shortPath(m.app.WS.Root))
		line("config", shortPath(m.app.Cfg.ConfigPath))
		b.WriteString("\n" + m.styles.Muted.Render("a auto-approve · t theme · b sidebar · m mode · esc close"))
	case "about":
		b.WriteString(m.styles.Accent.Bold(true).Render("About NimCode") + "\n\n")
		line("version", version.Info())
		line("platform", runtime.GOOS+"/"+runtime.GOARCH)
		line("go", runtime.Version())
		line("license", "Apache-2.0")
		line("repository", "github.com/krizzh7/NimCode")
		line("docs", "README.md · docs/architecture.md")
		b.WriteString("\n" + m.styles.Muted.Render("esc close"))
	}
	return m.styles.Palette.Width(width).Render(strings.TrimRight(b.String(), "\n"))
}

func budget(n int) string {
	if n == 0 {
		return "unlimited"
	}
	return fmt.Sprintf("%d", n)
}

func orDefault(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(session model)"
	}
	return s
}

// nextTheme cycles through the built-in themes.
func (m *Model) nextTheme() {
	for i, th := range Themes {
		if th.Name == m.theme.Name {
			m.setTheme(Themes[(i+1)%len(Themes)].Name)
			return
		}
	}
	m.setTheme(Themes[0].Name)
}
