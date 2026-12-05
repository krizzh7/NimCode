// Package verify runs a project's tests, parses failures, attributes them to
// changed files, and (optionally) drives a bounded repair loop.
//
// A result is only "passed" when a command was actually executed and exited
// successfully. There is no path that reports success without execution.
package verify

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	ctxpkg "github.com/nimcode/nimcode/internal/context"
	"github.com/nimcode/nimcode/internal/sandbox"
)

// Framework identifies the test runner.
type Framework string

const (
	FrameworkGo      Framework = "go"
	FrameworkNPM     Framework = "npm"
	FrameworkPytest  Framework = "pytest"
	FrameworkCargo   Framework = "cargo"
	FrameworkCTest   Framework = "ctest"
	FrameworkUnknown Framework = "unknown"
)

// Plan is the detected testing strategy.
type Plan struct {
	Framework    Framework
	Command      string
	Root         string
	RelatedTests []string
	Reasons      []string
}

// Detect inspects indexed manifests and picks a test command. It never claims
// a framework without evidence in the workspace.
func Detect(idx *ctxpkg.Index, root string, changed []string) Plan {
	p := Plan{Framework: FrameworkUnknown, Root: root}
	names := map[string]bool{}
	if idx != nil {
		for _, f := range idx.Files {
			names[path.Base(f.Rel)] = true
		}
	}
	has := func(name string) bool {
		if names[name] {
			return true
		}
		if root != "" {
			if st, err := os.Stat(filepath.Join(root, name)); err == nil && !st.IsDir() {
				return true
			}
		}
		return false
	}
	switch {
	case has("go.mod"):
		p.Framework, p.Command = FrameworkGo, "go test ./..."
		p.Reasons = append(p.Reasons, "go.mod present")
	case has("package.json"):
		p.Framework, p.Command = FrameworkNPM, "npm test"
		p.Reasons = append(p.Reasons, "package.json present")
	case has("pyproject.toml") || has("pytest.ini") || has("setup.py") || has("requirements.txt"):
		p.Framework, p.Command = FrameworkPytest, "python3 -m pytest -q"
		p.Reasons = append(p.Reasons, "Python project manifest present")
	case has("Cargo.toml"):
		p.Framework, p.Command = FrameworkCargo, "cargo test"
		p.Reasons = append(p.Reasons, "Cargo.toml present")
	case has("CMakeLists.txt"):
		p.Framework, p.Command = FrameworkCTest, "ctest --output-on-failure"
		p.Reasons = append(p.Reasons, "CMake project present")
	}
	if idx != nil && len(changed) > 0 {
		p.RelatedTests = idx.RelatedTests(changed)
	}
	return p
}

// Failure is one parsed test failure.
type Failure struct {
	Test    string
	File    string
	Line    int
	Message string
}

// Result is the outcome of one test execution.
type Result struct {
	Executed bool
	Command  string
	ExitCode int
	Duration time.Duration
	Output   string
	Failures []Failure
	Passed   bool
	TimedOut bool
	Skipped  int
	Reason   string
}

// Run executes the plan's command through the sandbox runner.
func Run(ctx context.Context, shell *sandbox.Runner, p Plan) Result {
	if p.Command == "" {
		return Result{Executed: false, Reason: "no test command could be detected"}
	}
	if shell == nil {
		return Result{Executed: false, Command: p.Command, Reason: "no shell runner configured"}
	}
	res := shell.Run(ctx, p.Command)
	out := res.Stdout
	if res.Stderr != "" {
		out = strings.TrimRight(out, "\n") + "\n" + res.Stderr
	}
	r := Result{
		Executed: true,
		Command:  p.Command,
		ExitCode: res.ExitCode,
		Duration: res.Duration,
		Output:   out,
		TimedOut: res.TimedOut,
	}
	r.Failures = Parse(p.Framework, out)
	r.Skipped = countSkipped(p.Framework, out)
	r.Passed = res.ExitCode == 0 && !res.TimedOut && !res.Cancelled && !looksFailed(p.Framework, out)
	switch {
	case res.TimedOut:
		r.Reason = "test command timed out"
	case !r.Passed && len(r.Failures) == 0:
		r.Reason = fmt.Sprintf("exit code %d", res.ExitCode)
	}
	return r
}

var skippedSummary = regexp.MustCompile(`(\d+)\s+skipped`)

// countSkipped reports tests the runner marked as skipped. It is separate from
// failures because a skipped test does not fail the suite.
func countSkipped(fw Framework, output string) int {
	n := 0
	for _, line := range strings.Split(output, "\n") {
		l := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(l, "--- SKIP:"):
			n++
		case strings.HasPrefix(l, "SKIPPED"):
			n++
		case strings.HasPrefix(l, "test ") && strings.HasSuffix(l, "ignored"):
			n++
		}
	}
	if fw == FrameworkPytest || fw == FrameworkUnknown {
		if mm := skippedSummary.FindStringSubmatch(output); mm != nil {
			if v, err := strconv.Atoi(mm[1]); err == nil && v > n {
				n = v
			}
		}
	}
	return n
}

func looksFailed(fw Framework, output string) bool {
	if fw != FrameworkGo {
		return false
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "--- FAIL:") || strings.HasPrefix(line, "FAIL\t") {
			return true
		}
	}
	return false
}

var (
	goFail     = regexp.MustCompile(`^--- FAIL: (\S+)`)
	goLoc      = regexp.MustCompile(`^\s+([\w./-]+\.go):(\d+): (.*)$`)
	goPackage  = regexp.MustCompile(`^FAIL\s+(\S+)`)
	pytestFail = regexp.MustCompile(`^FAILED\s+(\S+)(?:\s+-\s+(.*))?$`)
	pytestLoc  = regexp.MustCompile(`^([\w./-]+\.py):(\d+):\s*(.*)$`)
	cargoFail  = regexp.MustCompile(`^test (\S+) \.\.\. FAILED`)
	cargoPanic = regexp.MustCompile(`panicked at ([^:]+):(\d+):\d+:\s*(.*)`)
	npmFail    = regexp.MustCompile(`(?:✕|×|FAIL)\s+(.+)$`)
	genericLoc = regexp.MustCompile(`([\w./-]+\.(?:go|py|js|jsx|ts|tsx|rs|c|cc|cpp|h|hpp|java|rb|sh)):(\d+)`)
)

// Parse extracts failures from framework output. Unknown output still yields
// generic file:line failures rather than nothing.
func Parse(fw Framework, output string) []Failure {
	var out []Failure
	lines := strings.Split(output, "\n")
	cur := -1
	for _, line := range lines {
		switch fw {
		case FrameworkGo:
			if m := goFail.FindStringSubmatch(line); m != nil {
				out = append(out, Failure{Test: m[1]})
				cur = len(out) - 1
				continue
			}
			if cur >= 0 {
				if m := goLoc.FindStringSubmatch(line); m != nil {
					ln, _ := strconv.Atoi(m[2])
					if out[cur].File == "" {
						out[cur].File = m[1]
						out[cur].Line = ln
					}
					out[cur].Message = strings.TrimSpace(out[cur].Message + " " + m[3])
					continue
				}
			}
			if m := goPackage.FindStringSubmatch(line); m != nil {
				out = append(out, Failure{Test: m[1], Message: "package failed"})
				cur = len(out) - 1
			}
		case FrameworkPytest:
			if m := pytestFail.FindStringSubmatch(line); m != nil {
				file, test := splitPytestID(m[1])
				out = append(out, Failure{Test: test, File: file, Message: strings.TrimSpace(m[2])})
				cur = len(out) - 1
				continue
			}
			if m := pytestLoc.FindStringSubmatch(line); m != nil {
				ln, _ := strconv.Atoi(m[2])
				if cur >= 0 && out[cur].File == "" {
					out[cur].File = m[1]
					out[cur].Line = ln
					out[cur].Message = strings.TrimSpace(out[cur].Message + " " + m[3])
				}
			}
		case FrameworkCargo:
			if m := cargoFail.FindStringSubmatch(line); m != nil {
				out = append(out, Failure{Test: m[1]})
				cur = len(out) - 1
				continue
			}
			if m := cargoPanic.FindStringSubmatch(line); m != nil {
				ln, _ := strconv.Atoi(m[2])
				if cur >= 0 {
					out[cur].File, out[cur].Line = m[1], ln
					out[cur].Message = strings.TrimSpace(out[cur].Message + " " + m[3])
				}
			}
		case FrameworkNPM:
			if m := npmFail.FindStringSubmatch(line); m != nil {
				out = append(out, Failure{Test: strings.TrimSpace(m[1])})
				cur = len(out) - 1
			}
		}
		if m := genericLoc.FindStringSubmatch(line); m != nil {
			ln, _ := strconv.Atoi(m[2])
			if cur >= 0 && out[cur].File == "" {
				out[cur].File, out[cur].Line = m[1], ln
			}
		}
	}
	if len(out) == 0 {
		// Generic fallback: at least surface file:line locations.
		for _, line := range lines {
			if m := genericLoc.FindStringSubmatch(line); m != nil {
				ln, _ := strconv.Atoi(m[2])
				out = append(out, Failure{File: m[1], Line: ln, Message: strings.TrimSpace(line)})
			}
		}
	}
	return dedupeFailures(out)
}

func splitPytestID(id string) (file, test string) {
	if i := strings.Index(id, "::"); i >= 0 {
		return id[:i], id[i+2:]
	}
	return id, ""
}

func dedupeFailures(in []Failure) []Failure {
	seen := map[string]bool{}
	var out []Failure
	for _, f := range in {
		key := fmt.Sprintf("%s|%s|%d", f.Test, f.File, f.Line)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out
}

// Responsible maps failures to likely-causing changed files.
func Responsible(failures []Failure, changed []string, idx *ctxpkg.Index) []string {
	set := map[string]bool{}
	for _, c := range changed {
		set[path.Clean(strings.TrimPrefix(c, "./"))] = true
	}
	var out []string
	add := func(f string) {
		f = path.Clean(strings.TrimPrefix(f, "./"))
		if set[f] {
			out = appendUnique(out, f)
		}
	}
	for _, f := range failures {
		if f.File == "" {
			continue
		}
		add(f.File)
		if idx != nil {
			for _, dep := range idx.Impact([]string{f.File}) {
				add(dep)
			}
		}
	}
	if len(out) == 0 {
		for _, c := range changed {
			out = appendUnique(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// FixRequest is handed to a Fixer.
type FixRequest struct {
	Task        string
	Failures    []Failure
	Responsible []string
	Output      string
	Iteration   int
	Command     string
}

// FixResult describes an attempted repair.
type FixResult struct {
	Summary      string
	ChangedFiles []string
}

// Fixer proposes and applies a repair. Implementations must respect the
// permission engine; the engine never bypasses it.
type Fixer interface {
	Fix(ctx context.Context, req FixRequest) (FixResult, error)
}

// FixAttempt records one iteration.
type FixAttempt struct {
	Iteration int
	Before    Result
	Fix       FixResult
	Err       error
	After     *Result
	Duration  time.Duration
}

// Report is the grounded verification outcome.
type Report struct {
	Plan        Plan
	Initial     Result
	Final       Result
	Iterations  int
	Attempts    []FixAttempt
	Responsible []string
	Recovered   bool
	Success     bool
	Duration    time.Duration
}

// Render formats the report.
func (r Report) Render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Verification: %s\n", r.Plan.Command)
	fmt.Fprintf(&b, "  executed: %v  passed: %v  exit: %d  duration: %s\n", r.Final.Executed, r.Final.Passed, r.Final.ExitCode, r.Final.Duration.Round(time.Millisecond))
	if r.Final.Skipped > 0 {
		fmt.Fprintf(&b, "  skipped tests: %d\n", r.Final.Skipped)
	}
	if len(r.Plan.RelatedTests) > 0 {
		fmt.Fprintf(&b, "  related tests: %s\n", strings.Join(r.Plan.RelatedTests, ", "))
	}
	if len(r.Responsible) > 0 {
		fmt.Fprintf(&b, "  likely responsible: %s\n", strings.Join(r.Responsible, ", "))
	}
	for _, f := range r.Final.Failures {
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		fmt.Fprintf(&b, "  FAIL %s %s %s\n", f.Test, loc, strings.TrimSpace(f.Message))
	}
	fmt.Fprintf(&b, "  repair iterations: %d  recovered: %v\n", r.Iterations, r.Recovered)
	if r.Success {
		b.WriteString("  result: PASS (tests were executed)\n")
	} else {
		b.WriteString("  result: FAIL\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// Event reports progress from the repair loop.
type Event struct {
	Kind    string // tests, fix, fixed, failed, done
	Text    string
	Attempt *FixAttempt
}

// Engine runs verification and bounded repair.
type Engine struct {
	Shell         *sandbox.Runner
	Index         *ctxpkg.Index
	Fixer         Fixer
	MaxIterations int
	// BeforeFix may create a checkpoint. It returns a function called with the
	// final success state.
	BeforeFix func(ctx context.Context) (func(success bool), error)
}

// Verify runs tests once, then optionally repairs and reruns them.
func (e *Engine) Verify(ctx context.Context, task string, changed []string, fix bool, emit func(Event)) Report {
	start := time.Now()
	rep := Report{}
	rep.Plan = Detect(e.Index, e.Shell.Dir, changed)
	send := func(ev Event) {
		if emit != nil {
			emit(ev)
		}
	}
	send(Event{Kind: "tests", Text: "running " + rep.Plan.Command})
	rep.Initial = Run(ctx, e.Shell, rep.Plan)
	rep.Final = rep.Initial
	rep.Duration = time.Since(start)
	if rep.Initial.Passed {
		rep.Success = true
		send(Event{Kind: "done", Text: "tests passed"})
		return rep
	}
	rep.Responsible = Responsible(rep.Initial.Failures, changed, e.Index)
	if !fix || e.Fixer == nil {
		send(Event{Kind: "failed", Text: rep.Render()})
		return rep
	}
	max := e.MaxIterations
	if max <= 0 {
		max = 2
	}
	if max > 5 {
		max = 5
	}
	discard := func(bool) {}
	if e.BeforeFix != nil {
		if d, err := e.BeforeFix(ctx); err == nil {
			discard = d
		}
	}
	for i := 1; i <= max; i++ {
		if ctx.Err() != nil {
			break
		}
		attempt := FixAttempt{Iteration: i, Before: rep.Final}
		send(Event{Kind: "fix", Text: fmt.Sprintf("repair iteration %d/%d", i, max)})
		t0 := time.Now()
		fr, err := e.Fixer.Fix(ctx, FixRequest{
			Task: task, Failures: rep.Final.Failures, Responsible: rep.Responsible,
			Output: rep.Final.Output, Iteration: i, Command: rep.Plan.Command,
		})
		attempt.Fix, attempt.Err = fr, err
		attempt.Duration = time.Since(t0)
		rep.Iterations = i
		if err != nil {
			rep.Attempts = append(rep.Attempts, attempt)
			send(Event{Kind: "failed", Text: "repair failed: " + err.Error()})
			break
		}
		after := Run(ctx, e.Shell, rep.Plan)
		attempt.After = &after
		rep.Attempts = append(rep.Attempts, attempt)
		rep.Final = after
		if after.Passed {
			rep.Success = true
			rep.Recovered = true
			discard(true)
			send(Event{Kind: "fixed", Text: fmt.Sprintf("tests pass after %d repair(s)", i)})
			break
		}
		send(Event{Kind: "tests", Text: fmt.Sprintf("iteration %d still failing", i)})
	}
	if !rep.Success {
		discard(false)
	}
	rep.Duration = time.Since(start)
	send(Event{Kind: "done", Text: rep.Render()})
	return rep
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}
