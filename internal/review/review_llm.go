package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
)

// LLMReviewer asks a model for additional findings, then validates each one
// against the actual file contents. Findings that cite a nonexistent file,
// an out-of-range line, or evidence that is not on the cited line are rejected.
type LLMReviewer struct {
	Provider provider.Provider
	// ResponseFormat is passed through when the provider supports structured
	// output (the caller decides based on capabilities).
	ResponseFormat map[string]any
}

type modelFinding struct {
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Evidence string `json:"evidence"`
}

const reviewSystem = `You are a senior code reviewer. Analyze the provided unified diff and
report only defects that are visible in the changed lines: bugs, security
vulnerabilities, missing error handling, race conditions, resource leaks,
and missing tests. Do not report style preferences.

Respond with a JSON array and nothing else. Each element:
{"severity":"critical|high|medium|low|info","file":"path/as/in/diff","line":<new file line number>,"title":"short","detail":"why it is a problem and how to fix","evidence":"exact text from that line"}

Only cite a file and line that appears in the diff. If there are no real
problems, return [].`

// Review runs one model review pass.
func (l *LLMReviewer) Review(ctx context.Context, patch string, contents map[string]string) ([]Finding, int, error) {
	if l.Provider == nil {
		return nil, 0, errors.New("no reviewer provider configured")
	}
	if strings.TrimSpace(patch) == "" {
		return nil, 0, errors.New("empty diff")
	}
	if len(patch) > 120000 {
		patch = patch[:120000] + "\n... (patch truncated)"
	}
	var files []string
	for f := range contents {
		files = append(files, f)
	}
	req := provider.Request{
		Model: l.Provider.Model(),
		Messages: []conv.Message{
			{Role: conv.RoleSystem, Content: reviewSystem},
			{Role: conv.RoleUser, Content: "Changed files: " + strings.Join(files, ", ") + "\n\n```diff\n" + patch + "\n```"},
		},
		Temperature:    0.1,
		ResponseFormat: l.ResponseFormat,
	}
	stream, err := l.Provider.Chat(ctx, req)
	if err != nil {
		return nil, 0, err
	}
	defer stream.Close()
	var text strings.Builder
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		text.WriteString(ev.Text)
	}
	raw, err := extractJSONArray(text.String())
	if err != nil {
		return nil, 0, fmt.Errorf("reviewer response was not a JSON array: %w", err)
	}
	var items []modelFinding
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, 0, fmt.Errorf("reviewer JSON: %w", err)
	}
	var out []Finding
	rejected := 0
	for _, it := range items {
		f, ok := validateModelFinding(it, contents)
		if !ok {
			rejected++
			continue
		}
		out = append(out, f)
		if len(out) >= 50 {
			break
		}
	}
	return dedupe(out), rejected, nil
}

var fencedJSON = regexp.MustCompile("(?s)```(?:json)?\\s*(\\[.*?\\])\\s*```")

func extractJSONArray(s string) ([]byte, error) {
	if m := fencedJSON.FindStringSubmatch(s); m != nil {
		return []byte(m[1]), nil
	}
	start := strings.Index(s, "[")
	end := strings.LastIndex(s, "]")
	if start < 0 || end <= start {
		return nil, errors.New("no JSON array found")
	}
	return []byte(s[start : end+1]), nil
}

func validateModelFinding(it modelFinding, contents map[string]string) (Finding, bool) {
	file := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(it.File), "a/"), "b/")
	content, ok := contents[file]
	if !ok {
		return Finding{}, false
	}
	lines := strings.Split(content, "\n")
	if it.Line < 1 || it.Line > len(lines) {
		return Finding{}, false
	}
	title := sanitize(it.Title)
	if title == "" {
		return Finding{}, false
	}
	evidence := sanitize(it.Evidence)
	if evidence != "" {
		if !evidenceNear(lines, it.Line, evidence) {
			return Finding{}, false
		}
	}
	return Finding{
		Rule:     "model-" + slug(title),
		Severity: ParseSeverity(it.Severity),
		File:     file,
		Line:     it.Line,
		Title:    title,
		Detail:   sanitize(it.Detail),
		Evidence: evidence,
		Source:   "model",
	}, true
}

// evidenceNear reports whether evidence occurs on the cited line or within
// two lines of it.
func evidenceNear(lines []string, line int, evidence string) bool {
	idx := line - 1
	lo := idx - 2
	if lo < 0 {
		lo = 0
	}
	hi := idx + 2
	if hi >= len(lines) {
		hi = len(lines) - 1
	}
	for i := lo; i <= hi; i++ {
		if strings.Contains(lines[i], evidence) {
			return true
		}
	}
	return false
}

func sanitize(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func slug(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// Combine merges a deterministic report with validated model findings.
func Combine(det Report, modelFindings []Finding, rejected int) Report {
	det.Findings = dedupe(append(det.Findings, modelFindings...))
	det.Rejected += rejected
	det.Sort()
	return det
}
