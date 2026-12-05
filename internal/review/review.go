// Package review analyzes code changes independently of the agent that made
// them.
//
// Deterministic rules inspect the actual unified diff, so every finding is
// grounded in added or removed lines. An optional model reviewer can add
// findings, but each one is validated against the real file content and
// rejected when its file, line, or evidence does not exist.
package review

import (
	"fmt"
	"sort"
	"strings"
)

// Severity ranks a finding.
type Severity int

const (
	Info Severity = iota
	Low
	Medium
	High
	Critical
)

// ParseSeverity maps model text to a severity.
func ParseSeverity(s string) Severity {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical", "blocker":
		return Critical
	case "high", "major":
		return High
	case "medium", "moderate", "warning":
		return Medium
	case "low", "minor":
		return Low
	default:
		return Info
	}
}

func (s Severity) String() string {
	switch s {
	case Critical:
		return "critical"
	case High:
		return "high"
	case Medium:
		return "medium"
	case Low:
		return "low"
	default:
		return "info"
	}
}

// Finding is one review result.
type Finding struct {
	Rule     string   `json:"rule"`
	Severity Severity `json:"severity"`
	File     string   `json:"file"`
	Line     int      `json:"line"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Evidence string   `json:"evidence,omitempty"`
	Source   string   `json:"source"` // deterministic or model
}

// Report is the outcome of a review.
type Report struct {
	Findings  []Finding
	Files     int
	Added     int
	Removed   int
	Rejected  int
	PatchSize int
}

// Highest returns the worst severity present.
func (r Report) Highest() Severity {
	best := Info
	for _, f := range r.Findings {
		if f.Severity > best {
			best = f.Severity
		}
	}
	return best
}

// Counts returns findings per severity.
func (r Report) Counts() map[Severity]int {
	m := map[Severity]int{}
	for _, f := range r.Findings {
		m[f.Severity]++
	}
	return m
}

// CountAtLeast counts findings at or above sev.
func (r Report) CountAtLeast(sev Severity) int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity >= sev {
			n++
		}
	}
	return n
}

// Sort orders findings by severity (worst first), then file and line.
func (r *Report) Sort() {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Severity != b.Severity {
			return a.Severity > b.Severity
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
}

// Render formats the report for a terminal or Markdown block.
func (r Report) Render() string {
	counts := r.Counts()
	var summary []string
	for _, s := range []Severity{Critical, High, Medium, Low, Info} {
		if counts[s] > 0 {
			summary = append(summary, fmt.Sprintf("%d %s", counts[s], s))
		}
	}
	if len(summary) == 0 {
		summary = []string{"no findings"}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Review: %d file(s), +%d -%d · %s\n", r.Files, r.Added, r.Removed, strings.Join(summary, ", "))
	if r.Rejected > 0 {
		fmt.Fprintf(&b, "(%d model finding(s) rejected because they did not match the code)\n", r.Rejected)
	}
	for _, f := range r.Findings {
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		fmt.Fprintf(&b, "\n[%s] %s  %s\n", strings.ToUpper(f.Severity.String()), loc, f.Title)
		if f.Detail != "" {
			fmt.Fprintf(&b, "  %s\n", f.Detail)
		}
		if f.Evidence != "" {
			fmt.Fprintf(&b, "  > %s\n", truncate(strings.TrimSpace(f.Evidence), 200))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func dedupe(in []Finding) []Finding {
	seen := map[string]bool{}
	var out []Finding
	for _, f := range in {
		key := fmt.Sprintf("%s|%s|%d|%s", f.Rule, f.File, f.Line, f.Title)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out
}
