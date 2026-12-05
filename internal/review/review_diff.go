package review

import (
	"regexp"
	"strconv"
	"strings"
)

// diffLine is one added or removed line with its location.
type diffLine struct {
	File string
	Line int
	Text string
}

type parsedDiff struct {
	Files   []string
	Added   []diffLine
	Removed []diffLine
	FileSet map[string]bool
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// parsePatch extracts added and removed lines with file and line numbers.
func parsePatch(patch string) parsedDiff {
	pd := parsedDiff{FileSet: map[string]bool{}}
	addFile := func(f string) {
		if f == "" || pd.FileSet[f] {
			return
		}
		pd.FileSet[f] = true
		pd.Files = append(pd.Files, f)
	}
	file := ""
	oldLine, newLine := 0, 0
	inHunk := false
	for _, raw := range strings.Split(patch, "\n") {
		raw = strings.TrimRight(raw, "\r")
		switch {
		case strings.HasPrefix(raw, "diff --git "):
			inHunk = false
			file = ""
		case strings.HasPrefix(raw, "+++ "):
			p := strings.TrimPrefix(raw, "+++ ")
			if p == "/dev/null" {
				continue
			}
			file = cleanDiffPath(p)
			addFile(file)
		case strings.HasPrefix(raw, "--- "):
			if file == "" {
				p := strings.TrimPrefix(raw, "--- ")
				if p != "/dev/null" {
					file = cleanDiffPath(p)
					addFile(file)
				}
			}
		case strings.HasPrefix(raw, "@@"):
			if mm := hunkRe.FindStringSubmatch(raw); mm != nil {
				oldLine, _ = strconv.Atoi(mm[1])
				newLine, _ = strconv.Atoi(mm[2])
				inHunk = true
			}
		case inHunk:
			if strings.HasPrefix(raw, "+") {
				pd.Added = append(pd.Added, diffLine{File: file, Line: newLine, Text: raw[1:]})
				newLine++
			} else if strings.HasPrefix(raw, "-") {
				pd.Removed = append(pd.Removed, diffLine{File: file, Line: oldLine, Text: raw[1:]})
				oldLine++
			} else if strings.HasPrefix(raw, " ") {
				oldLine++
				newLine++
			} else if strings.HasPrefix(raw, "\\") {
				// "\ No newline at end of file"
			} else {
				inHunk = false
			}
		}
	}
	return pd
}

func cleanDiffPath(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.IndexByte(p, '\t'); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimPrefix(p, "a/")
	p = strings.TrimPrefix(p, "b/")
	return p
}

type lineRule struct {
	id     string
	sev    Severity
	re     *regexp.Regexp
	title  string
	detail string
}

var secretRe = regexp.MustCompile(`(?i)(sk-[a-z0-9]{16,}|nvapi-[a-z0-9_-]{16,}|AKIA[0-9A-Z]{16}|ghp_[a-z0-9]{20,}|["'](api[_-]?key|secret|password|token)["']\s*[:=]\s*["'][^"']{12,}["'])`)

var addedRules = []lineRule{
	{"external-process", Medium, regexp.MustCompile(`\bexec\.Command(Context)?\s*\(`), "spawns an external process", "Validate every argument and never interpolate untrusted input into a shell."},
	{"shell-interpretation", High, regexp.MustCompile(`(?i)\bshell\s*=\s*True`), "enables shell interpretation", "Pass an argument vector instead of a shell string."},
	{"dynamic-eval", High, regexp.MustCompile(`\b(eval|exec)\s*\(`), "evaluates dynamic code", "Dynamic evaluation of untrusted input is remote code execution."},
	{"os-system", High, regexp.MustCompile(`\bos\.system\s*\(`), "calls os.system", "Use a subprocess with an argument vector."},
	{"insecure-tls", High, regexp.MustCompile(`InsecureSkipVerify\s*:\s*true`), "disables TLS certificate verification", "This permits man-in-the-middle attacks."},
	{"weak-hash", Medium, regexp.MustCompile(`\b(md5|sha1)\.New\s*\(`), "uses a weak hash", "Use SHA-256 or better for security-relevant hashing."},
	{"hardcoded-secret", Critical, secretRe, "possible hardcoded credential", "Move the secret to an environment variable and rotate it."},
	{"sql-string", High, regexp.MustCompile(`(?i)(fmt\.Sprintf|\.format\(|\+\s*)[^;\n]*(select|insert|update|delete)[^;\n]*`), "builds SQL by string concatenation", "Use parameterized queries to avoid injection."},
	{"world-writable", Medium, regexp.MustCompile(`0o?777\b`), "sets world-writable permissions", "Grant the narrowest permissions needed."},
	{"path-prefix-check", Medium, regexp.MustCompile(`strings\.HasPrefix\([^)]*(path|dir|root|base)`), "uses a string prefix as a path check", "Use filepath.Rel or filepath.IsLocal; /ws must not contain /ws-evil."},
	{"broad-auto-approval", High, regexp.MustCompile(`SetAuto\s*\(\s*true|SetAllowDestructive\s*\(\s*true`), "enables broad auto-approval", "Auto-approval must not cover destructive operations."},
	{"panic", Medium, regexp.MustCompile(`^\s*panic\(`), "panics instead of returning an error", "A library panic takes down the whole process."},
	{"log-fatal", Medium, regexp.MustCompile(`\blog\.Fatal`), "terminates the process from library code", "Return an error to the caller."},
	{"unsafe-pointer", Medium, regexp.MustCompile(`\bunsafe\.Pointer`), "uses unsafe.Pointer", "Justify and document the memory-safety assumption."},
	{"unfinished-marker", Info, regexp.MustCompile(`\b(TODO|FIXME|XXX)\b`), "unfinished marker added", "Track or resolve before shipping."},
	{"http-default", Low, regexp.MustCompile(`\bhttp\.(Get|DefaultClient)\b`), "HTTP call without an explicit timeout", "A missing timeout can hang the agent."},
}

var removedRules = []lineRule{
	{"removed-permission-check", High, regexp.MustCompile(`(ClassDestructive|ChoiceDeny|permissions\.Allowed|\.Decide\()`), "removes a permission check", "Removing authorization code can make tool execution bypassable."},
	{"removed-destructive-check", High, regexp.MustCompile(`Destructive`), "removes destructive-operation handling", "Destructive commands must always require explicit approval."},
}

// AnalyzeDiff applies deterministic rules to a unified diff.
func AnalyzeDiff(patch string) Report {
	pd := parsePatch(patch)
	rep := Report{Files: len(pd.Files), PatchSize: len(patch)}
	var findings []Finding
	for _, l := range pd.Added {
		if isComment(l.Text) {
			continue
		}
		for _, r := range addedRules {
			if loc := r.re.FindString(l.Text); loc != "" {
				findings = append(findings, Finding{
					Rule: r.id, Severity: r.sev, File: l.File, Line: l.Line,
					Title: r.title, Detail: r.detail, Evidence: strings.TrimSpace(l.Text), Source: "deterministic",
				})
			}
		}
	}
	addedText := strings.Join(lineTexts(pd.Added), "\n")
	for _, l := range pd.Removed {
		if isComment(l.Text) {
			continue
		}
		for _, r := range removedRules {
			match := r.re.FindString(l.Text)
			if match == "" {
				continue
			}
			// Only report when the check was not replaced elsewhere.
			if strings.Contains(addedText, strings.TrimSpace(match)) {
				continue
			}
			findings = append(findings, Finding{
				Rule: r.id, Severity: r.sev, File: l.File, Line: l.Line,
				Title: r.title, Detail: r.detail, Evidence: strings.TrimSpace(l.Text), Source: "deterministic",
			})
		}
	}
	// Test removal: removed test functions without at least as many added.
	removedTests := map[string]int{}
	addedTests := map[string]int{}
	testFunc := regexp.MustCompile(`^\s*func (Test|Benchmark|Fuzz)`)
	for _, l := range pd.Removed {
		if strings.HasSuffix(l.File, "_test.go") && testFunc.MatchString(l.Text) {
			removedTests[l.File]++
		}
	}
	for _, l := range pd.Added {
		if strings.HasSuffix(l.File, "_test.go") && testFunc.MatchString(l.Text) {
			addedTests[l.File]++
		}
	}
	for file, n := range removedTests {
		if n > addedTests[file] {
			findings = append(findings, Finding{
				Rule: "tests-removed", Severity: Medium, File: file, Line: 0,
				Title:    "test functions were removed",
				Detail:   "Removing coverage makes regressions harder to detect.",
				Evidence: "", Source: "deterministic",
			})
		}
	}
	// Missing tests: production code changed, no test file changed.
	prodChanged := false
	testChanged := false
	firstProd := ""
	for _, f := range pd.Files {
		if strings.HasSuffix(f, "_test.go") || strings.Contains(f, "/tests/") {
			testChanged = true
			continue
		}
		if strings.HasSuffix(f, ".go") || strings.HasSuffix(f, ".py") || strings.HasSuffix(f, ".ts") || strings.HasSuffix(f, ".js") || strings.HasSuffix(f, ".rs") {
			prodChanged = true
			if firstProd == "" {
				firstProd = f
			}
		}
	}
	if prodChanged && !testChanged {
		findings = append(findings, Finding{
			Rule: "no-test-changes", Severity: Info, File: firstProd, Line: 0,
			Title:  "production code changed without test changes",
			Detail: "Consider adding or updating tests for the new behavior.",
			Source: "deterministic",
		})
	}
	// Counts exclude diff metadata.
	for _, l := range pd.Added {
		if !strings.HasPrefix(l.Text, "+++") {
			rep.Added++
		}
	}
	rep.Removed = len(pd.Removed)
	rep.Findings = dedupe(findings)
	rep.Sort()
	return rep
}

func lineTexts(lines []diffLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

func isComment(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	for _, p := range []string{"//", "/*", "* ", "<!--", "#"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}
