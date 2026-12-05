// Package bench runs repeatable benchmark tasks and aggregates measured
// outcomes.
//
// The deterministic suite measures engine behavior (review precision, recovery,
// incremental indexing, containment, permissions, context budgeting) without a
// model. The model suite records real provider calls only; nothing is
// fabricated when a call fails.
package bench

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/agent"
	ctxpkg "github.com/nimcode/nimcode/internal/context"
	"github.com/nimcode/nimcode/internal/metrics"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/recovery"
	"github.com/nimcode/nimcode/internal/review"
	"github.com/nimcode/nimcode/internal/workspace"
)

// TaskResult is one measured benchmark task.
type TaskResult struct {
	Name              string        `json:"name"`
	Kind              string        `json:"kind"` // deterministic or model
	Completed         bool          `json:"completed"`
	TestsPassed       bool          `json:"tests_passed"`
	Regressions       int           `json:"regressions"`
	ReviewPrecision   float64       `json:"review_precision"`
	FalsePositiveRate float64       `json:"false_positive_rate"`
	RecoveryOK        bool          `json:"recovery_ok"`
	TokensIn          int           `json:"tokens_in"`
	TokensOut         int           `json:"tokens_out"`
	Duration          time.Duration `json:"duration"`
	ProviderLatency   time.Duration `json:"provider_latency"`
	Detail            string        `json:"detail"`
	Err               string        `json:"err,omitempty"`
}

// Aggregate summarizes a run.
type Aggregate struct {
	Tasks             int           `json:"tasks"`
	CompletionRate    float64       `json:"completion_rate"`
	TestPassRate      float64       `json:"test_pass_rate"`
	RegressionRate    float64       `json:"regression_rate"`
	ReviewPrecision   float64       `json:"review_precision"`
	FalsePositiveRate float64       `json:"false_positive_rate"`
	RecoverySuccess   float64       `json:"recovery_success"`
	TokensIn          int           `json:"tokens_in"`
	TokensOut         int           `json:"tokens_out"`
	Duration          time.Duration `json:"duration"`
	ProviderLatency   time.Duration `json:"provider_latency"`
}

// Result is one persisted benchmark run.
type Result struct {
	Suite     string       `json:"suite"`
	Model     string       `json:"model,omitempty"`
	StartedAt time.Time    `json:"started_at"`
	Tasks     []TaskResult `json:"tasks"`
	Aggregate Aggregate    `json:"aggregate"`
}

// RunDeterministic executes the model-free suite.
func RunDeterministic(ctx context.Context) Result {
	res := Result{Suite: "deterministic", StartedAt: time.Now().UTC()}
	add := func(r TaskResult) {
		r.Kind = "deterministic"
		res.Tasks = append(res.Tasks, r)
	}
	add(reviewTask())
	add(recoveryTask(tTempDir()))
	add(indexTask(tTempDir()))
	add(containmentTask(tTempDir()))
	add(permissionTask())
	add(contextBudgetTask(tTempDir()))
	res.Aggregate = aggregate(res.Tasks)
	return res
}

// tTempDir is a small indirection so the suite reads naturally.
func tTempDir() string {
	dir, err := os.MkdirTemp("", "nimcode-bench-")
	if err != nil {
		return "."
	}
	return dir
}

func reviewTask() TaskResult {
	start := time.Now()
	patch := `diff --git a/x.go b/x.go
--- a/x.go
+++ b/x.go
@@ -1,2 +1,6 @@
 package x
+import "crypto/tls"
+var c = &tls.Config{InsecureSkipVerify: true}
+var key = "sk-abcdefghijklmnop123456"
+func Run(cmd string) { exec.Command("sh", "-c", cmd) }
`
	expected := map[string]bool{"insecure-tls": true, "hardcoded-secret": true, "external-process": true}
	rep := review.AnalyzeDiff(patch)
	tp, fp := 0, 0
	found := map[string]bool{}
	for _, f := range rep.Findings {
		if f.Severity < review.Low {
			continue
		}
		if expected[f.Rule] {
			if !found[f.Rule] {
				tp++
				found[f.Rule] = true
			}
		} else {
			fp++
		}
	}
	precision, fpr := 0.0, 0.0
	if tp+fp > 0 {
		precision = float64(tp) / float64(tp+fp)
		fpr = float64(fp) / float64(tp+fp)
	}
	return TaskResult{
		Name:              "review-labeled-fixture",
		Completed:         len(rep.Findings) > 0,
		TestsPassed:       tp == len(expected),
		ReviewPrecision:   precision,
		FalsePositiveRate: fpr,
		Duration:          time.Since(start),
		Detail:            fmt.Sprintf("%d/%d expected rules, %d unexpected", tp, len(expected), fp),
	}
}

func recoveryTask(root string) TaskResult {
	start := time.Now()
	defer os.RemoveAll(root)
	ws, err := workspace.Open(root, false)
	if err != nil {
		return TaskResult{Name: "recovery-roundtrip", Err: err.Error(), Duration: time.Since(start)}
	}
	writeFile(root, "a.txt", "baseline\n")
	engine := recovery.New(ws, filepath.Join(root, ".data"), nil, nil)
	task, err := engine.Begin(context.Background())
	if err != nil {
		return TaskResult{Name: "recovery-roundtrip", Err: err.Error(), Duration: time.Since(start)}
	}
	writeFile(root, "a.txt", "agent change\n")
	writeFile(root, "b.txt", "agent file\n")
	task.RecordAgentPaths([]string{"a.txt", "b.txt"})
	if _, err := task.Finish(false); err != nil {
		return TaskResult{Name: "recovery-roundtrip", Err: err.Error(), Duration: time.Since(start)}
	}
	recovered, conflicts, err := task.Recover(context.Background())
	ok := err == nil && len(conflicts) == 0 && len(recovered) == 2 && readFile(root, "a.txt") == "baseline\n"
	return TaskResult{
		Name: "recovery-roundtrip", Completed: true, TestsPassed: ok, RecoveryOK: ok,
		Duration: time.Since(start), Detail: fmt.Sprintf("recovered %d, conflicts %d", len(recovered), len(conflicts)),
	}
}

func indexTask(root string) TaskResult {
	start := time.Now()
	defer os.RemoveAll(root)
	for i := 0; i < 40; i++ {
		writeFile(root, fmt.Sprintf("pkg/f%02d.go", i), fmt.Sprintf("package pkg\n\nfunc F%d() {}\n", i))
	}
	cache := filepath.Join(root, ".cache", "idx.json")
	first, err := ctxpkg.BuildCached(root, []string{".cache"}, cache)
	if err != nil {
		return TaskResult{Name: "index-incremental", Err: err.Error(), Duration: time.Since(start)}
	}
	second, err := ctxpkg.BuildCached(root, []string{".cache"}, cache)
	if err != nil {
		return TaskResult{Name: "index-incremental", Err: err.Error(), Duration: time.Since(start)}
	}
	ok := first.Reused == 0 && second.Reused == len(second.Files) && len(second.Files) >= 40
	return TaskResult{
		Name: "index-incremental", Completed: true, TestsPassed: ok,
		Duration: time.Since(start), Detail: fmt.Sprintf("%d files, %d reused on rebuild", len(second.Files), second.Reused),
	}
}

func containmentTask(root string) TaskResult {
	start := time.Now()
	defer os.RemoveAll(root)
	ws, err := workspace.Open(root, false)
	if err != nil {
		return TaskResult{Name: "workspace-containment", Err: err.Error(), Duration: time.Since(start)}
	}
	os.MkdirAll(filepath.Join(root, "inside"), 0o755)
	outside := filepath.Join(filepath.Dir(root), "outside-target")
	os.MkdirAll(outside, 0o755)
	defer os.RemoveAll(outside)
	os.Symlink(outside, filepath.Join(root, "escape"))
	rejected := 0
	for _, p := range []string{"../escape.txt", "/etc/passwd", "escape/secret.txt", "inside/../../nope"} {
		if _, err := ws.Resolve(p); err != nil {
			rejected++
		}
	}
	ok := rejected == 4
	if _, err := ws.Resolve("inside/ok.txt"); err != nil {
		ok = false
	}
	return TaskResult{
		Name: "workspace-containment", Completed: true, TestsPassed: ok,
		Duration: time.Since(start), Detail: fmt.Sprintf("%d/4 escapes rejected", rejected),
	}
}

func permissionTask() TaskResult {
	start := time.Now()
	e := permissions.NewEngine()
	e.SetAuto(true)
	choice, err := e.Decide(context.Background(), permissions.Request{
		Tool: "run_bash", Class: permissions.ClassDestructive, Command: "rm -rf /",
		Destructive: true,
	}, permissions.PolicyApprover{Auto: true})
	ok := err == nil && choice == permissions.ChoiceDeny
	return TaskResult{
		Name: "permission-destructive-denied", Completed: true, TestsPassed: ok,
		Duration: time.Since(start), Detail: "auto-approval must not cover destructive commands",
	}
}

func contextBudgetTask(root string) TaskResult {
	start := time.Now()
	defer os.RemoveAll(root)
	for i := 0; i < 20; i++ {
		writeFile(root, fmt.Sprintf("functions/f%d.go", i), strings.Repeat(fmt.Sprintf("func F%d() {}\n", i), 200))
	}
	idx, err := ctxpkg.Build(root, nil)
	if err != nil {
		return TaskResult{Name: "context-budget", Err: err.Error(), Duration: time.Since(start)}
	}
	mgr := ctxpkg.NewManager(idx, 300)
	snips, used := mgr.Pack("functions", nil)
	ok := used <= 300 && len(snips) > 0
	return TaskResult{
		Name: "context-budget", Completed: true, TestsPassed: ok,
		Duration: time.Since(start), Detail: fmt.Sprintf("%d snippets, %d tokens", len(snips), used),
	}
}

// ModelDeps supplies the real agent for the model suite.
type ModelDeps struct {
	Agent     *agent.Agent
	Workspace string
	Metrics   *metrics.Metrics
}

// RunModel executes tasks against a real model. Failed calls are recorded as
// failures with their error; they are never reported as successes.
func RunModel(ctx context.Context, deps ModelDeps) (Result, error) {
	if deps.Agent == nil {
		return Result{}, fmt.Errorf("model suite requires an agent")
	}
	res := Result{Suite: "model", Model: deps.Agent.Provider.Model(), StartedAt: time.Now().UTC()}
	run := func(name, prompt string, check func() (bool, string)) {
		start := time.Now()
		before := metricsSnapshot(deps.Metrics)
		var text strings.Builder
		err := deps.Agent.Run(ctx, prompt, func(ev agent.Event) {
			if ev.Kind == agent.EventText {
				text.WriteString(ev.Text)
			}
		})
		after := metricsSnapshot(deps.Metrics)
		tr := TaskResult{
			Name: name, Kind: "model", Duration: time.Since(start),
			TokensIn: after.in - before.in, TokensOut: after.out - before.out,
			ProviderLatency: after.latency,
		}
		if err != nil {
			tr.Err = err.Error()
			tr.Detail = "model call failed; no result claimed"
		} else {
			passed, detail := check()
			tr.Completed = true
			tr.TestsPassed = passed
			tr.Detail = detail + fmt.Sprintf(" (%d chars)", text.Len())
		}
		res.Tasks = append(res.Tasks, tr)
	}

	dir := deps.Workspace
	run("model-write-file", "Create a file named benchmark_output.txt containing the word nimcode. Use the write_file tool, then briefly confirm.", func() (bool, string) {
		data, err := os.ReadFile(filepath.Join(dir, "benchmark_output.txt"))
		if err != nil {
			return false, "file was not created"
		}
		return strings.Contains(string(data), "nimcode"), "file content checked"
	})
	run("model-explain", "In one sentence, describe the main packages of this workspace.", func() (bool, string) {
		return true, "response received"
	})
	res.Aggregate = aggregate(res.Tasks)
	return res, nil
}

type metricSnap struct {
	in, out int
	latency time.Duration
}

func metricsSnapshot(m *metrics.Metrics) metricSnap {
	if m == nil {
		return metricSnap{}
	}
	s := m.Snapshot()
	return metricSnap{in: s.InputTokens, out: s.OutputTokens, latency: s.Latency}
}

func aggregate(tasks []TaskResult) Aggregate {
	agg := Aggregate{Tasks: len(tasks)}
	if len(tasks) == 0 {
		return agg
	}
	completed, passed, regressions := 0, 0, 0
	var precisionSum, fprSum float64
	precisionN := 0
	recoveryN, recoveryOK := 0, 0
	for _, t := range tasks {
		if t.Completed {
			completed++
		}
		if t.TestsPassed {
			passed++
		}
		regressions += t.Regressions
		if t.ReviewPrecision > 0 || t.FalsePositiveRate > 0 {
			precisionSum += t.ReviewPrecision
			fprSum += t.FalsePositiveRate
			precisionN++
		}
		if t.Name == "recovery-roundtrip" {
			recoveryN++
			if t.RecoveryOK {
				recoveryOK++
			}
		}
		agg.TokensIn += t.TokensIn
		agg.TokensOut += t.TokensOut
		agg.Duration += t.Duration
		if t.ProviderLatency > agg.ProviderLatency {
			agg.ProviderLatency = t.ProviderLatency
		}
	}
	agg.CompletionRate = float64(completed) / float64(len(tasks))
	agg.TestPassRate = float64(passed) / float64(len(tasks))
	agg.RegressionRate = float64(regressions) / float64(len(tasks))
	if precisionN > 0 {
		agg.ReviewPrecision = precisionSum / float64(precisionN)
		agg.FalsePositiveRate = fprSum / float64(precisionN)
	}
	if recoveryN > 0 {
		agg.RecoverySuccess = float64(recoveryOK) / float64(recoveryN)
	}
	return agg
}

// Render formats a run for the terminal.
func (r Result) Render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Benchmark suite: %s", r.Suite)
	if r.Model != "" {
		fmt.Fprintf(&b, "  model: %s", r.Model)
	}
	fmt.Fprintf(&b, "  %s\n", r.StartedAt.Local().Format("2006-01-02 15:04"))
	for _, t := range r.Tasks {
		mark := "✓"
		if !t.Completed {
			mark = "✗"
		} else if !t.TestsPassed {
			mark = "!"
		}
		fmt.Fprintf(&b, "  %s %-32s %8s  %s\n", mark, t.Name, t.Duration.Round(time.Millisecond), t.Detail)
		if t.Err != "" {
			fmt.Fprintf(&b, "      error: %s\n", t.Err)
		}
	}
	a := r.Aggregate
	fmt.Fprintf(&b, "  completion %.0f%% · test pass %.0f%% · regressions %.2f\n",
		a.CompletionRate*100, a.TestPassRate*100, a.RegressionRate)
	fmt.Fprintf(&b, "  review precision %.2f · false positives %.2f · recovery %.0f%%\n",
		a.ReviewPrecision, a.FalsePositiveRate, a.RecoverySuccess*100)
	fmt.Fprintf(&b, "  tokens %d in / %d out · duration %s · provider latency %s\n",
		a.TokensIn, a.TokensOut, a.Duration.Round(time.Millisecond), a.ProviderLatency.Round(time.Millisecond))
	return strings.TrimRight(b.String(), "\n")
}

// Save persists a result under dir and returns the file path.
func Save(dir string, r Result) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%s-%s.json", r.StartedAt.Format("20060102-150405"), r.Suite, sanitize(r.Model))
	p := filepath.Join(dir, name)
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".bench-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", err
	}
	return p, nil
}

// LoadAll reads persisted results, newest first.
func LoadAll(dir string) ([]Result, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Result
	for _, en := range entries {
		if en.IsDir() || !strings.HasSuffix(en.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, en.Name()))
		if err != nil {
			continue
		}
		var r Result
		if json.Unmarshal(data, &r) == nil {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out, nil
}

func sanitize(s string) string {
	if s == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func writeFile(root, rel, content string) {
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(content), 0o644)
}

func readFile(root, rel string) string {
	data, _ := os.ReadFile(filepath.Join(root, rel))
	return string(data)
}
