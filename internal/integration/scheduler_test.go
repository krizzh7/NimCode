package integration

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func taskIDs(t *testing.T, s *Store, group string) map[string]string {
	t.Helper()
	list, err := s.Tasks(context.Background(), group)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, task := range list {
		out[task.Title] = task.ID
	}
	return out
}

func TestScheduleDependenciesAndConcurrency(t *testing.T) {
	s, ctx := setupGroup(t)
	ids := map[string]string{}
	add := func(title string, deps []string) {
		task, err := s.AddTask(ctx, "team", title, "", "ses_1", deps, 0)
		if err != nil {
			t.Fatal(err)
		}
		ids[title] = task.ID
	}
	add("A", nil)
	add("B", nil)
	add("C", []string{ids["A"]})
	add("D", []string{ids["B"]})
	add("E", []string{ids["C"], ids["D"]})

	var current, maxSeen int32
	order := map[string][]string{}
	exec := func(_ context.Context, task Task) (string, error) {
		n := atomic.AddInt32(&current, 1)
		for {
			m := atomic.LoadInt32(&maxSeen)
			if n <= m || atomic.CompareAndSwapInt32(&maxSeen, m, n) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		atomic.AddInt32(&current, -1)
		return "done " + task.Title, nil
	}
	res, err := s.Schedule(ctx, "team", exec, ScheduleOptions{MaxConcurrency: 2}, func(ev ScheduleEvent) {
		if ev.Kind == "start" {
			order[ev.Title] = append(order[ev.Title], ev.TaskID)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Completed) != 5 || len(res.Failed) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if maxSeen > 2 {
		t.Fatalf("concurrency cap exceeded: %d", maxSeen)
	}
	if maxSeen < 2 {
		t.Fatalf("expected parallel execution, max seen %d", maxSeen)
	}
	tasks, _ := s.Tasks(ctx, "team")
	for _, task := range tasks {
		if task.Status != "Completed" || task.Report == "" {
			t.Fatalf("task not completed with report: %+v", task)
		}
	}
	_ = ids
}

func TestScheduleFailureBlocksDependents(t *testing.T) {
	s, ctx := setupGroup(t)
	a, _ := s.AddTask(ctx, "team", "A", "", "", nil, 0)
	b, _ := s.AddTask(ctx, "team", "B", "", "", []string{a.ID}, 0)
	exec := func(_ context.Context, task Task) (string, error) {
		if task.ID == a.ID {
			return "", errors.New("boom")
		}
		return "ok", nil
	}
	res, err := s.Schedule(ctx, "team", exec, ScheduleOptions{MaxConcurrency: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failed) != 1 || res.Failed[0] != a.ID {
		t.Fatalf("result: %+v", res)
	}
	tasks, _ := s.Tasks(ctx, "team")
	for _, task := range tasks {
		if task.ID == b.ID && task.Status != "Pending" {
			t.Fatalf("dependent ran after failure: %+v", task)
		}
	}
}

func TestScheduleMaxTasks(t *testing.T) {
	s, ctx := setupGroup(t)
	for i := 0; i < 5; i++ {
		s.AddTask(ctx, "team", "task", "", "", nil, 0)
	}
	res, err := s.Schedule(ctx, "team", func(context.Context, Task) (string, error) { return "ok", nil }, ScheduleOptions{MaxTasks: 2, MaxConcurrency: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Started != 2 || len(res.Completed) != 2 {
		t.Fatalf("hop limit not enforced: %+v", res)
	}
}

func TestScheduleTimeout(t *testing.T) {
	s, ctx := setupGroup(t)
	s.AddTask(ctx, "team", "slow", "", "", nil, 0)
	res, err := s.Schedule(ctx, "team", func(ctx context.Context, _ Task) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}, ScheduleOptions{MaxConcurrency: 1, TaskTimeout: 50 * time.Millisecond}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Failed) != 1 {
		t.Fatalf("timeout not recorded: %+v", res)
	}
	tasks, _ := s.Tasks(ctx, "team")
	if tasks[0].Status != "Failed" {
		t.Fatalf("status: %s", tasks[0].Status)
	}
}

func TestScheduleCancellation(t *testing.T) {
	s, _ := setupGroup(t)
	ctx, cancel := context.WithCancel(context.Background())
	for i := 0; i < 3; i++ {
		s.AddTask(ctx, "team", "task", "", "", nil, 0)
	}
	started := make(chan struct{}, 3)
	exec := func(ctx context.Context, _ Task) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}
	go func() {
		<-started
		cancel()
	}()
	res, err := s.Schedule(ctx, "team", exec, ScheduleOptions{MaxConcurrency: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cancelled) == 0 {
		t.Fatalf("cancellation not recorded: %+v", res)
	}
}
