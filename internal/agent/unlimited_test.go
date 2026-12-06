package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
)

func TestUnlimitedStepsRunBeyondOldDefault(t *testing.T) {
	var scripts [][]provider.Event
	for i := 0; i < 25; i++ {
		scripts = append(scripts, []provider.Event{td(0, fmt.Sprintf("c%d", i), "list_files", fmt.Sprintf(`{"path":"p%d"}`, i))})
	}
	scripts = append(scripts, []provider.Event{text("finished")})
	p := newFake(scripts...)
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.MaxSteps = 0
	a.MaxStalledSteps = 0
	if err := a.Run(context.Background(), "long task", nil); err != nil {
		t.Fatal(err)
	}
	if len(p.requests()) != 26 {
		t.Fatalf("expected 26 model calls, got %d", len(p.requests()))
	}
}

func TestNoProgressStopsUnlimitedRun(t *testing.T) {
	p := newFake(
		[]provider.Event{td(0, "c1", "read_file", `{"path":"missing-a.txt"}`)},
		[]provider.Event{td(0, "c2", "read_file", `{"path":"missing-b.txt"}`)},
		[]provider.Event{td(0, "c3", "read_file", `{"path":"missing-c.txt"}`)},
	)
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.MaxSteps = 0
	a.MaxStalledSteps = 2
	err := a.Run(context.Background(), "keep going", nil)
	if err == nil || !strings.Contains(err.Error(), "no progress") {
		t.Fatalf("err: %v", err)
	}
	if len(p.requests()) != 2 {
		t.Fatalf("no-progress protection did not stop at 2 steps: %d", len(p.requests()))
	}
}

func TestRepeatedIdenticalToolCallBlocked(t *testing.T) {
	call := func(id string) []provider.Event {
		return []provider.Event{td(0, id, "list_files", `{}`)}
	}
	p := newFake(call("c1"), call("c2"), call("c3"), []provider.Event{text("done")})
	a, _, _ := testAgent(t, p, autoEngine(), nil)
	a.MaxSteps = 0
	a.MaxStalledSteps = 0
	if err := a.Run(context.Background(), "repeat", nil); err != nil {
		t.Fatal(err)
	}
	var contents []string
	for _, msg := range a.History() {
		if msg.Role == conv.RoleTool {
			contents = append(contents, msg.Content)
		}
	}
	if len(contents) != 3 {
		t.Fatalf("tool results: %d", len(contents))
	}
	if !strings.Contains(contents[2], "repeated identical") {
		t.Fatalf("third identical call was not blocked: %q", contents[2])
	}
	if strings.Contains(contents[0], "repeated identical") || strings.Contains(contents[1], "repeated identical") {
		t.Fatal("legitimate retries were blocked too early")
	}
}
