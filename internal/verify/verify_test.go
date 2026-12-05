package verify

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ctxpkg "github.com/nimcode/nimcode/internal/context"
	"github.com/nimcode/nimcode/internal/sandbox"
)

func shell(t *testing.T) *sandbox.Runner {
	t.Helper()
	return &sandbox.Runner{Dir: t.TempDir(), Timeout: 5 * time.Second, MaxBytes: 64 << 10, Shell: "bash"}
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectGo(t *testing.T) {
	root := t.TempDir()
	write(t, root, "go.mod", "module x\n")
	write(t, root, "pkg/a.go", "package pkg\n")
	write(t, root, "pkg/a_test.go", "package pkg\nimport \"testing\"\nfunc TestA(t *testing.T){}\n")
	idx, err := ctxpkg.Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := Detect(idx, root, []string{"pkg/a.go"})
	if p.Framework != FrameworkGo || p.Command != "go test ./..." {
		t.Fatalf("plan: %+v", p)
	}
	if len(p.RelatedTests) != 1 || p.RelatedTests[0] != "pkg/a_test.go" {
		t.Fatalf("related tests: %v", p.RelatedTests)
	}
}

func TestDetectUnknown(t *testing.T) {
	p := Detect(nil, t.TempDir(), nil)
	if p.Framework != FrameworkUnknown || p.Command != "" {
		t.Fatalf("plan: %+v", p)
	}
}

const goOutput = `=== RUN   TestOne
--- FAIL: TestOne (0.00s)
    one_test.go:12: expected 1 got 2
=== RUN   TestTwo
--- FAIL: TestTwo (0.00s)
    sub/two_test.go:4: nil map
FAIL	example.com/x/pkg	0.02s
`

func TestParseGo(t *testing.T) {
	f := Parse(FrameworkGo, goOutput)
	if len(f) != 3 { // two tests plus the package failure
		t.Fatalf("failures: %+v", f)
	}
	if f[0].Test != "TestOne" || f[0].File != "one_test.go" || f[0].Line != 12 || !strings.Contains(f[0].Message, "expected 1") {
		t.Fatalf("first: %+v", f[0])
	}
	if f[1].File != "sub/two_test.go" || f[1].Line != 4 {
		t.Fatalf("second: %+v", f[1])
	}
}

func TestParsePytest(t *testing.T) {
	out := `tests/test_math.py:14: in test_add
    assert add(1, 1) == 3
FAILED tests/test_math.py::test_add - AssertionError: assert 2 == 3
`
	f := Parse(FrameworkPytest, out)
	if len(f) != 1 {
		t.Fatalf("failures: %+v", f)
	}
	if f[0].File != "tests/test_math.py" || f[0].Test != "test_add" || !strings.Contains(f[0].Message, "AssertionError") {
		t.Fatalf("failure: %+v", f[0])
	}
}

func TestParseCargo(t *testing.T) {
	out := `test math::add ... FAILED
thread 'math::add' panicked at src/math.rs:9:5:
assertion failed
`
	f := Parse(FrameworkCargo, out)
	if len(f) == 0 || f[0].Test != "math::add" {
		t.Fatalf("failures: %+v", f)
	}
	if f[0].File != "src/math.rs" || f[0].Line != 9 {
		t.Fatalf("location: %+v", f[0])
	}
}

func TestParseGenericFallback(t *testing.T) {
	f := Parse(FrameworkUnknown, "error at internal/x.go:42: something broke\n")
	if len(f) != 1 || f[0].File != "internal/x.go" || f[0].Line != 42 {
		t.Fatalf("failures: %+v", f)
	}
}

func TestRunExecutesAndReportsExit(t *testing.T) {
	r := Run(context.Background(), shell(t), Plan{Framework: FrameworkGo, Command: "echo '--- FAIL: TestX'; exit 3"})
	if !r.Executed {
		t.Fatal("not executed")
	}
	if r.Passed {
		t.Fatal("failed command reported as passed")
	}
	if r.ExitCode != 3 {
		t.Fatalf("exit: %d", r.ExitCode)
	}
	if len(r.Failures) == 0 || r.Failures[0].Test != "TestX" {
		t.Fatalf("failures: %+v", r.Failures)
	}
}

func TestRunWithoutCommand(t *testing.T) {
	r := Run(context.Background(), shell(t), Plan{})
	if r.Executed || r.Passed {
		t.Fatalf("result: %+v", r)
	}
}

func TestRunExitZeroButFailMarkerIsNotPassed(t *testing.T) {
	r := Run(context.Background(), shell(t), Plan{Framework: FrameworkGo, Command: "echo '--- FAIL: TestSneaky'; exit 0"})
	if r.Passed {
		t.Fatal("exit 0 with a FAIL marker was reported as passed")
	}
}

func TestRunTimeoutIsNotPassed(t *testing.T) {
	sh := shell(t)
	sh.Timeout = 150 * time.Millisecond
	r := Run(context.Background(), sh, Plan{Framework: FrameworkGo, Command: "sleep 5"})
	if !r.TimedOut || r.Passed {
		t.Fatalf("result: %+v", r)
	}
}

type stubFixer struct {
	err   error
	calls int
	onFix func()
}

func (s *stubFixer) Fix(_ context.Context, _ FixRequest) (FixResult, error) {
	s.calls++
	if s.onFix != nil {
		s.onFix()
	}
	return FixResult{Summary: "stub fix"}, s.err
}

func goWorkspace(t *testing.T, testBody string) *sandbox.Runner {
	t.Helper()
	// The parent `go test` exports GOROOT for the toolchain it selected. If
	// that toolchain was auto-downloaded, a nested `go` from PATH can be a
	// different version and mix GOROOT with its own tools. This is a
	// development-environment artifact, not application behavior.
	t.Setenv("GOROOT", "")
	t.Setenv("GOTOOLCHAIN", "local")
	dir := t.TempDir()
	write(t, dir, "go.mod", "module example.com/verifytest\n\ngo 1.21\n")
	write(t, dir, "counter_test.go", testBody)
	return &sandbox.Runner{Dir: dir, Timeout: 2 * time.Minute, MaxBytes: 256 << 10, Shell: "bash"}
}

const passingTest = `package verifytest

import "testing"

func TestPass(t *testing.T) {}
`

const counterTest = `package verifytest

import (
	"os"
	"testing"
)

func TestCounter(t *testing.T) {
	b, _ := os.ReadFile("count")
	n := 0
	if len(b) > 0 {
		n = int(b[0] - '0')
	}
	n++
	os.WriteFile("count", []byte{byte('0' + n)}, 0o644)
	if n < 2 {
		t.Fatalf("still failing at %d", n)
	}
}
`

const alwaysFailTest = `package verifytest

import "testing"

func TestAlways(t *testing.T) { t.Fatal("nope") }
`

func TestVerifyPasses(t *testing.T) {
	e := &Engine{Shell: goWorkspace(t, passingTest)}
	rep := e.Verify(context.Background(), "task", nil, false, nil)
	if !rep.Initial.Executed {
		t.Fatalf("no command was executed: %+v", rep.Plan)
	}
	if !rep.Success || !rep.Initial.Passed {
		t.Fatalf("expected pass: %+v", rep)
	}
	if !strings.Contains(rep.Render(), "result: PASS") {
		t.Fatalf("render:\n%s", rep.Render())
	}
}

func TestDetectFromFilesystem(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "go.mod", "module x\n")
	p := Detect(nil, dir, nil)
	if p.Framework != FrameworkGo {
		t.Fatalf("plan: %+v", p)
	}
}

func TestVerifyRepairLoop(t *testing.T) {
	e := &Engine{Shell: goWorkspace(t, counterTest), Fixer: &stubFixer{}, MaxIterations: 2}
	var events []string
	rep := e.Verify(context.Background(), "fix it", nil, true, func(ev Event) { events = append(events, ev.Kind) })
	if !rep.Success || !rep.Recovered {
		t.Fatalf("not recovered: %+v\n%s", rep, rep.Final.Output)
	}
	if rep.Iterations != 1 || len(rep.Attempts) != 1 {
		t.Fatalf("iterations: %d attempts: %d", rep.Iterations, len(rep.Attempts))
	}
	if !strings.Contains(strings.Join(events, ","), "fixed") {
		t.Fatalf("events: %v", events)
	}
}

func TestVerifyIterationLimit(t *testing.T) {
	e := &Engine{Shell: goWorkspace(t, alwaysFailTest), Fixer: &stubFixer{}, MaxIterations: 2}
	rep := e.Verify(context.Background(), "never fixable", nil, true, nil)
	if rep.Success || rep.Recovered {
		t.Fatalf("reported success: %+v", rep)
	}
	if rep.Iterations != 2 || len(rep.Attempts) != 2 {
		t.Fatalf("limit not enforced: iter=%d attempts=%d", rep.Iterations, len(rep.Attempts))
	}
}

func TestVerifyFixerErrorStops(t *testing.T) {
	e := &Engine{Shell: goWorkspace(t, alwaysFailTest), Fixer: &stubFixer{err: context.DeadlineExceeded}, MaxIterations: 3}
	rep := e.Verify(context.Background(), "task", nil, true, nil)
	if rep.Success || rep.Iterations != 1 {
		t.Fatalf("report: %+v", rep)
	}
}

func TestVerifyNoFixer(t *testing.T) {
	e := &Engine{Shell: goWorkspace(t, alwaysFailTest)}
	rep := e.Verify(context.Background(), "task", nil, true, nil)
	if rep.Iterations != 0 || rep.Success {
		t.Fatalf("report: %+v", rep)
	}
}

func TestVerifyCheckpointHooks(t *testing.T) {
	var results []bool
	e := &Engine{
		Shell: goWorkspace(t, alwaysFailTest),
		Fixer: &stubFixer{},
		BeforeFix: func(context.Context) (func(bool), error) {
			return func(success bool) { results = append(results, success) }, nil
		},
		MaxIterations: 1,
	}
	e.Verify(context.Background(), "task", nil, true, nil)
	if len(results) != 1 || results[0] {
		t.Fatalf("checkpoint not finalized as failed: %v", results)
	}
}

func TestResponsibleMapping(t *testing.T) {
	failures := []Failure{{File: "a.go"}, {File: "c.go"}, {Test: "no file"}}
	got := Responsible(failures, []string{"a.go", "b.go"}, nil)
	if len(got) != 1 || got[0] != "a.go" {
		t.Fatalf("responsible: %v", got)
	}
	got = Responsible(nil, []string{"a.go", "b.go"}, nil)
	if len(got) != 2 {
		t.Fatalf("fallback: %v", got)
	}
}

func TestRunCountsSkipped(t *testing.T) {
	r := Run(context.Background(), shell(t), Plan{Framework: FrameworkGo, Command: `echo '--- SKIP: TestSkipped'; echo '--- PASS: TestOk'; exit 0`})
	if !r.Passed {
		t.Fatalf("skipped test should not fail the suite: %+v", r)
	}
	if r.Skipped != 1 {
		t.Fatalf("skipped: %d", r.Skipped)
	}
	if rep := (Report{Final: r}); !strings.Contains(rep.Render(), "skipped tests: 1") {
		t.Fatalf("report:\n%s", rep.Render())
	}
	r = Run(context.Background(), shell(t), Plan{Framework: FrameworkPytest, Command: `echo '1 skipped in 0.10s'; exit 0`})
	if r.Skipped != 1 {
		t.Fatalf("pytest skipped summary: %d", r.Skipped)
	}
}
