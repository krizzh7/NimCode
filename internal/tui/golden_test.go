package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// normalizeView removes run-dependent values so rendering can be compared.
func normalizeView(m *Model, v string) string {
	if m.app.WS != nil && m.app.WS.Root != "" {
		v = strings.ReplaceAll(v, m.app.WS.Root, "<workspace>")
		v = strings.ReplaceAll(v, shortPath(m.app.WS.Root), "<ws>")
	}
	return v
}

func goldenView(t *testing.T, name string, width, height int) {
	t.Helper()
	m, _ := testModel(t)
	m.pulse = 0
	m.memMB = 0
	// Deterministic workspace label and a duration that stays stable for the
	// duration of a test run (0s would flip to 1s under load).
	if m.app.WS != nil {
		m.app.WS.Root = "/tmp/nimcode-golden"
	}
	m.sessionStart = time.Now().Add(-90 * time.Second)
	if width != 120 || height != 40 {
		m, _ = step(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	}
	got := normalizeView(m, m.View())
	path := filepath.Join("testdata", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden %s; run UPDATE_GOLDEN=1 go test ./internal/tui", path)
	}
	if string(want) != got {
		t.Fatalf("golden mismatch for %s\n--- want ---\n%s\n--- got ---\n%s", name, want, got)
	}
}

func TestGoldenHome120x40(t *testing.T) { goldenView(t, "home_120x40", 120, 40) }
func TestGoldenHome80x24(t *testing.T)  { goldenView(t, "home_80x24", 80, 24) }
