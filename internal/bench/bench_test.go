package bench

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/provider"
)

func TestRunDeterministic(t *testing.T) {
	res := RunDeterministic(context.Background())
	if res.Suite != "deterministic" {
		t.Fatalf("suite: %s", res.Suite)
	}
	if len(res.Tasks) != 6 {
		t.Fatalf("tasks: %d", len(res.Tasks))
	}
	for _, task := range res.Tasks {
		if !task.Completed {
			t.Fatalf("task did not complete: %+v", task)
		}
		if !task.TestsPassed {
			t.Fatalf("task check failed: %+v", task)
		}
	}
	a := res.Aggregate
	if a.Tasks != 6 || a.CompletionRate != 1 {
		t.Fatalf("aggregate: %+v", a)
	}
	if a.RecoverySuccess != 1 {
		t.Fatalf("recovery: %+v", a)
	}
	if a.ReviewPrecision < 0.99 {
		t.Fatalf("review precision: %+v", a)
	}
	if a.TestPassRate < 0.99 {
		t.Fatalf("test pass rate: %+v", a)
	}
	if a.FalsePositiveRate > 0.01 {
		t.Fatalf("false positives: %+v", a)
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	res := RunDeterministic(context.Background())
	res.Model = "test/model"
	p, err := Save(dir, res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p, ".json") {
		t.Fatalf("path: %s", p)
	}
	all, err := LoadAll(dir)
	if err != nil || len(all) != 1 {
		t.Fatalf("load: %v %v", all, err)
	}
	if all[0].Suite != "deterministic" || all[0].Model != "test/model" || len(all[0].Tasks) != 6 {
		t.Fatalf("roundtrip: %+v", all[0])
	}
	if _, err := LoadAll(filepath.Join(dir, "missing")); err != nil {
		t.Fatalf("missing dir should be empty, not an error: %v", err)
	}
}

func TestRender(t *testing.T) {
	res := RunDeterministic(context.Background())
	out := res.Render()
	for _, want := range []string{"Benchmark suite: deterministic", "completion", "review precision", "recovery", "tokens"} {
		if !strings.Contains(out, want) {
			t.Fatalf("render missing %q:\n%s", want, out)
		}
	}
}

type failingProvider struct{}

func (failingProvider) Name() string    { return "failing" }
func (failingProvider) Model() string   { return "failing-model" }
func (failingProvider) SetModel(string) {}
func (failingProvider) BaseURL() string { return "http://failing" }
func (failingProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{}
}
func (failingProvider) Chat(context.Context, provider.Request) (provider.Stream, error) {
	return nil, errors.New("provider is down")
}

func TestModelSuiteRecordsRealFailures(t *testing.T) {
	a := agent.New(failingProvider{}, nil, agent.ModeAgent, ".")
	a.MaxSteps = 1
	res, err := RunModel(context.Background(), ModelDeps{Agent: a, Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Suite != "model" || res.Model != "failing-model" {
		t.Fatalf("result: %+v", res)
	}
	if len(res.Tasks) != 2 {
		t.Fatalf("tasks: %d", len(res.Tasks))
	}
	for _, task := range res.Tasks {
		if task.Completed {
			t.Fatalf("failed call reported as completed: %+v", task)
		}
		if task.Err == "" {
			t.Fatalf("failure not recorded: %+v", task)
		}
	}
	if res.Aggregate.CompletionRate != 0 {
		t.Fatalf("aggregate fabricated success: %+v", res.Aggregate)
	}
	if !strings.Contains(res.Render(), "error: provider is down") {
		t.Fatalf("error not rendered:\n%s", res.Render())
	}
}

func TestRunModelRequiresAgent(t *testing.T) {
	if _, err := RunModel(context.Background(), ModelDeps{}); err == nil {
		t.Fatal("expected an error without an agent")
	}
}
