package app

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// DependencyReport summarizes the import graph, or details one file when a
// target is given. It is read-only.
func (a *App) DependencyReport(target string) string {
	a.idxMu.RLock()
	idx := a.Index
	a.idxMu.RUnlock()
	if idx == nil {
		return "workspace index unavailable"
	}
	g := idx.DependencyGraph()
	if strings.TrimSpace(target) == "" {
		edges := 0
		for _, v := range g {
			edges += len(v)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "dependency summary\n  files: %d\n  resolved edges: %d\n", len(idx.Files), edges)
		bounds := idx.Boundaries()
		counts := map[string]int{}
		for _, x := range bounds {
			counts[x.Kind]++
		}
		fmt.Fprintf(&b, "  boundaries: %d cycle(s), %d test-imported-by-production, %d high-fan-in\n",
			counts["import-cycle"], counts["test-imported-by-production"], counts["high-fan-in"])
		for _, x := range bounds {
			switch x.Kind {
			case "import-cycle":
				fmt.Fprintf(&b, "  cycle: %s\n", x.Detail)
			case "high-fan-in":
				fmt.Fprintf(&b, "  hub: %s ← %d files\n", x.Detail, len(x.Files))
			case "test-imported-by-production":
				fmt.Fprintf(&b, "  test imported by production: %s ← %s\n", x.Detail, strings.Join(capList(x.Files, 6), ", "))
			}
		}
		return strings.TrimRight(b.String(), "\n")
	}

	target = filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(target), "./"))
	f, ok := idx.Find(target)
	if !ok {
		return "not indexed: " + target
	}
	var b strings.Builder
	lang := f.Lang
	if lang == "" {
		lang = "text"
	}
	fmt.Fprintf(&b, "file: %s  [%s, %d lines]\n", f.Rel, lang, f.Lines)
	if len(f.Symbols) > 0 {
		fmt.Fprintf(&b, "  symbols: %s\n", strings.Join(capList(f.Symbols, 12), ", "))
	}
	if len(f.Imports) > 0 {
		fmt.Fprintf(&b, "  imports: %s\n", strings.Join(capList(f.Imports, 12), ", "))
	}
	if out := g[f.Rel]; len(out) > 0 {
		b.WriteString("  depends on:\n")
		for _, x := range capList(out, 20) {
			b.WriteString("    → " + x + "\n")
		}
	}
	rev := reverseGraph(g)
	if deps := rev[f.Rel]; len(deps) > 0 {
		b.WriteString("  imported by:\n")
		for _, x := range capList(deps, 20) {
			b.WriteString("    ← " + x + "\n")
		}
	}
	impact := idx.Impact([]string{f.Rel})
	fmt.Fprintf(&b, "  impact (transitive dependents): %d\n", len(impact))
	for _, x := range capList(impact, 15) {
		b.WriteString("    · " + x + "\n")
	}
	if tests := idx.RelatedTests([]string{f.Rel}); len(tests) > 0 {
		b.WriteString("  related tests:\n")
		for _, x := range capList(tests, 15) {
			b.WriteString("    ✓ " + x + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func reverseGraph(g map[string][]string) map[string][]string {
	rev := map[string][]string{}
	for from, tos := range g {
		for _, to := range tos {
			rev[to] = append(rev[to], from)
		}
	}
	return rev
}

func capList(in []string, max int) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	if len(out) > max {
		out = append(out[:max], "…")
	}
	return out
}
