package tui

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestNoHardcodedColorsOutsideTheme enforces a single source of color truth.
func TestNoHardcodedColorsOutsideTheme(t *testing.T) {
	hexColor := regexp.MustCompile(`#[0-9a-fA-F]{3,8}`)
	blackANSI := regexp.MustCompile(`lipgloss\.Color\("(0|black)"\)`)
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		name := en.Name()
		if en.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "theme.go" {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if hexColor.MatchString(line) || blackANSI.MatchString(line) {
				t.Errorf("%s:%d hardcodes a color outside theme.go: %s", name, i+1, trimmed)
			}
		}
	}
}
