package tui

import (
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
)

var (
	mdCache   = map[string]string{}
	mdCacheMu sync.Mutex
)

// renderMarkdown renders Markdown for the terminal, falling back to plain
// text. Results are cached by style, width, and content prefix.
func renderMarkdown(md string, width int, style string) string {
	if strings.TrimSpace(md) == "" {
		return ""
	}
	if width < 20 {
		width = 20
	}
	key := style + "|" + itoa(width) + "|" + md
	mdCacheMu.Lock()
	if v, ok := mdCache[key]; ok {
		mdCacheMu.Unlock()
		return v
	}
	mdCacheMu.Unlock()

	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(style),
		glamour.WithWordWrap(width),
	)
	out := md
	if err == nil {
		if s, rerr := r.Render(md); rerr == nil {
			out = s
		}
	}
	out = strings.TrimRight(out, "\n")

	mdCacheMu.Lock()
	if len(mdCache) > 256 {
		mdCache = map[string]string{}
	}
	mdCache[key] = out
	mdCacheMu.Unlock()
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
