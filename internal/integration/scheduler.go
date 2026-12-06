package integration

import (
	"context"
	"fmt"
	"time"
)

// TaskExecutor runs one task. It must honor context cancellation.
type TaskExecutor func(ctx context.Context, task Task) (report string, err error)

// ScheduleOptions bounds a scheduling run.
type ScheduleOptions struct {
	MaxConcurrency int
	TaskTimeout    time.Duration
	MaxTasks       int
}

// ScheduleEvent reports scheduler progress.
type ScheduleEvent struct {
	Kind   string // start, done, cancelled
	TaskID string
	Title  string
	Report string
	Err    error
}

// ScheduleResult summarizes a run.
type ScheduleResult struct {
	Completed []string
	Failed    []string
	Cancelled []string
	Started   int
}

// Schedule executes ready tasks concurrently while respecting dependency
// ordering, a concurrency cap, a per-task timeout, a total task cap, and
// context cancellation. It never runs a task whose dependencies did not
// complete, and it never starts more than MaxTasks tasks.
func (s *Store) Schedule(ctx context.Context, groupID string, exec TaskExecutor, opts ScheduleOptions, emit func(ScheduleEvent)) (ScheduleResult, error) {
	var res ScheduleResult
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return res, err
	}
	if exec == nil {
		return res, fmt.Errorf("no task executor")
	}
	if opts.MaxConcurrency <= 0 {
		opts.MaxConcurrency = 2
	}
	if opts.MaxConcurrency > 8 {
		opts.MaxConcurrency = 8
	}
	if opts.TaskTimeout <= 0 {
		opts.TaskTimeout = 10 * time.Minute
	}
	if opts.MaxTasks <= 0 {
		opts.MaxTasks = 50
	}
	type done struct {
		id        string
		report    string
		err       error
		cancelled bool
	}
	results := make(chan done, opts.MaxConcurrency)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	running := 0
	started := 0
	stopped := false
	send := func(ev ScheduleEvent) {
		if emit != nil {
			emit(ev)
		}
	}
	for {
		for !stopped && running < opts.MaxConcurrency && started < opts.MaxTasks {
			task, err := s.NextTask(ctx, g.ID)
			if err != nil {
				return res, err
			}
			if task == nil {
				break
			}
			if err := s.SetTaskStatus(ctx, task.ID, "Running", ""); err != nil {
				return res, err
			}
			running++
			started++
			res.Started++
			send(ScheduleEvent{Kind: "start", TaskID: task.ID, Title: task.Title})
			t := *task
			go func() {
				tctx, tcancel := context.WithTimeout(runCtx, opts.TaskTimeout)
				defer tcancel()
				report, err := exec(tctx, t)
				results <- done{id: t.ID, report: report, err: err, cancelled: runCtx.Err() != nil}
			}()
		}
		if running == 0 {
			break
		}
		select {
		case d := <-results:
			running--
			switch {
			case d.cancelled:
				_ = s.SetTaskStatus(context.Background(), d.id, "Cancelled", "")
				res.Cancelled = append(res.Cancelled, d.id)
				send(ScheduleEvent{Kind: "cancelled", TaskID: d.id})
			case d.err != nil:
				_ = s.SetTaskStatus(context.Background(), d.id, "Failed", d.err.Error())
				res.Failed = append(res.Failed, d.id)
				send(ScheduleEvent{Kind: "done", TaskID: d.id, Err: d.err})
			default:
				_ = s.SetTaskStatus(context.Background(), d.id, "Completed", d.report)
				res.Completed = append(res.Completed, d.id)
				send(ScheduleEvent{Kind: "done", TaskID: d.id, Report: d.report})
			}
		case <-ctx.Done():
			stopped = true
			cancel()
		}
	}
	return res, nil
}
