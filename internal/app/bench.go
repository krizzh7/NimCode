package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/nimcode/nimcode/internal/bench"
)

// BenchmarkDir is where benchmark results are persisted.
func (a *App) BenchmarkDir() string { return filepath.Join(a.Cfg.DataDir(), "benchmarks") }

// RunBenchmark executes the deterministic suite, or the model suite when
// requested. The model suite requires a configured API key and records real
// provider calls only.
func (a *App) RunBenchmark(ctx context.Context, modelSuite bool) (bench.Result, error) {
	if !modelSuite {
		return bench.RunDeterministic(ctx), nil
	}
	if !a.Cfg.HasAPIKey() {
		return bench.Result{}, fmt.Errorf("model benchmark requires an API key in %s", a.Cfg.APIKeyEnv)
	}
	return bench.RunModel(ctx, bench.ModelDeps{Agent: a.Agent, Workspace: a.WS.Root, Metrics: a.Metrics})
}

// SaveBenchmark persists a result and returns its path.
func (a *App) SaveBenchmark(r bench.Result) (string, error) { return bench.Save(a.BenchmarkDir(), r) }

// BenchmarkHistory returns persisted results, newest first.
func (a *App) BenchmarkHistory() ([]bench.Result, error) { return bench.LoadAll(a.BenchmarkDir()) }
