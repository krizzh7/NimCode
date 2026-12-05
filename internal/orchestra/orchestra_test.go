package orchestra

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/agent"
)

type stubRunner struct {
	results map[Role]StageResult
	errs    map[Role]error
	reqs    []StageRequest
}

func (s *stubRunner) RunStage(_ context.Context, req StageRequest, emit func(agent.Event)) (StageResult, error) {
	s.reqs = append(s.reqs, req)
	if emit != nil {
		emit(agent.Event{Kind: agent.EventText, Text: "streaming " + string(req.Stage.Role)})
	}
	if err := s.errs[req.Stage.Role]; err != nil {
		return StageResult{}, err
	}
	if r, ok := s.results[req.Stage.Role]; ok {
		return r, nil
	}
	text := "completed " + string(req.Stage.Role)
	if req.Stage.Role == RoleArchitect {
		text = "Plan: inspect internal/agent/agent.go and internal/tools/executor.go. Add the feature, cover it with tests, and run go test ./... to verify."
	}
	return StageResult{Text: text, ToolCalls: 1}, nil
}

func TestPipelineCompletes(t *testing.T) {
	stub := &stubRunner{}
	o := New(stub)
	var events []Event
	rep, err := o.Run(context.Background(), "add feature", func(ev Event) { events = append(events, ev) })
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Success || len(rep.Outputs) != 5 {
		t.Fatalf("report: %+v", rep)
	}
	if rep.Outputs[0].Role != RoleArchitect || rep.Outputs[4].Role != RoleSecurity {
		t.Fatalf("order: %+v", rep.Outputs)
	}
	if len(stub.reqs) != 5 {
		t.Fatalf("requests: %d", len(stub.reqs))
	}
	dev := stub.reqs[1]
	if dev.Prior[0].Role != RoleArchitect || !strings.Contains(dev.Stage.Prompt(dev.Task, dev.Prior), "internal/agent") {
		t.Fatalf("developer did not receive the plan: %+v", dev.Prior)
	}
	// Modes give each stage its tool permissions.
	want := map[Role]agent.Mode{RoleArchitect: agent.ModePlan, RoleDeveloper: agent.ModeAgent, RoleReviewer: agent.ModeReview, RoleTester: agent.ModeAgent, RoleSecurity: agent.ModeAsk}
	for _, r := range stub.reqs {
		if r.Stage.Mode != want[r.Stage.Role] {
			t.Fatalf("%s mode %s", r.Stage.Role, r.Stage.Mode)
		}
		if r.Stage.MaxSteps <= 0 {
			t.Fatalf("%s has no step budget", r.Stage.Role)
		}
	}
	starts, ends, agentEvents := 0, 0, 0
	for _, ev := range events {
		switch ev.Kind {
		case EventStageStart:
			starts++
		case EventStageEnd:
			ends++
		case EventAgent:
			agentEvents++
		}
	}
	if starts != 5 || ends != 5 || agentEvents != 5 {
		t.Fatalf("events: start=%d end=%d agent=%d", starts, ends, agentEvents)
	}
}

func TestStageErrorStopsPipeline(t *testing.T) {
	stub := &stubRunner{errs: map[Role]error{RoleReviewer: errors.New("model unavailable")}}
	o := New(stub)
	rep, err := o.Run(context.Background(), "task", nil)
	if err == nil || !strings.Contains(err.Error(), "reviewer") {
		t.Fatalf("err: %v", err)
	}
	if rep.Success {
		t.Fatal("marked successful")
	}
	if len(rep.Outputs) != 3 {
		t.Fatalf("outputs: %d", len(rep.Outputs))
	}
	if len(stub.reqs) != 3 {
		t.Fatalf("kept running: %d stages", len(stub.reqs))
	}
}

func TestCompletionCriteria(t *testing.T) {
	stub := &stubRunner{results: map[Role]StageResult{RoleArchitect: {Text: "short"}}}
	o := New(stub)
	if _, err := o.Run(context.Background(), "task", nil); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatalf("err: %v", err)
	}
	stub = &stubRunner{results: map[Role]StageResult{RoleDeveloper: {Text: "  "}}}
	o = New(stub)
	if _, err := o.Run(context.Background(), "task", nil); err == nil || !strings.Contains(err.Error(), "no output") {
		t.Fatalf("err: %v", err)
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stub := &stubRunner{}
	o := New(stub)
	if _, err := o.Run(ctx, "task", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err: %v", err)
	}
	if len(stub.reqs) != 0 {
		t.Fatal("stages ran after cancellation")
	}
}

func TestDetectConflicts(t *testing.T) {
	got := DetectConflicts(map[string][]string{
		"a.go": {"developer"},
		"b.go": {"developer", "testing"},
		"c.go": {"reviewer", "developer", "testing"},
	})
	if len(got) != 2 {
		t.Fatalf("conflicts: %+v", got)
	}
	if got[0].File != "b.go" || got[0].Stages[0] != "developer" || got[0].Stages[1] != "testing" {
		t.Fatalf("first: %+v", got[0])
	}
	if got[1].File != "c.go" || len(got[1].Stages) != 3 {
		t.Fatalf("second: %+v", got[1])
	}
}

func TestReportConflictFromFileOwners(t *testing.T) {
	stub := &stubRunner{results: map[Role]StageResult{
		RoleDeveloper: {Text: "done", Files: []string{"shared.go"}},
		RoleTester:    {Text: "done", Files: []string{"shared.go"}},
	}}
	rep, err := New(stub).Run(context.Background(), "task", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Conflicts) != 1 || rep.Conflicts[0].File != "shared.go" {
		t.Fatalf("conflicts: %+v", rep.Conflicts)
	}
}
