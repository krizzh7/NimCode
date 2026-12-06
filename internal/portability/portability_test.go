package portability

import (
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/continuity"
	"github.com/nimcode/nimcode/internal/conv"
)

func longMsg(role, text string) conv.Message {
	return conv.Message{Role: role, Content: strings.Repeat(text, 40)}
}

func TestPackPreservesObjectiveAndNewestTurn(t *testing.T) {
	snap := Build(SessionSnapshot{
		SessionID: "ses_1", SourceModel: "claude", Objective: "finish the auth refactor",
		Messages: []conv.Message{
			longMsg(conv.RoleUser, "old request "),
			longMsg(conv.RoleAssistant, "old answer "),
			{Role: conv.RoleUser, Content: "newest question"},
		},
	})
	pkg := Pack(snap, "gpt", 200, 0)
	if len(pkg.Items) == 0 || pkg.Items[0].Source != "objective" {
		t.Fatalf("objective not first: %+v", pkg.Items)
	}
	if pkg.UsedTokens > 200 {
		t.Fatalf("budget exceeded: %d", pkg.UsedTokens)
	}
	if len(pkg.Excluded) == 0 && len(pkg.Summarized) == 0 {
		t.Fatalf("exclusions not reported: %+v", pkg)
	}
	joined := ""
	for _, it := range pkg.Items {
		joined += it.Text
	}
	if !strings.Contains(joined, "newest question") {
		t.Fatalf("newest turn missing: %+v", pkg.Items)
	}
	if !strings.Contains(pkg.Report(), "excluded:") {
		t.Fatalf("report: %s", pkg.Report())
	}
}

func TestPackNeverOrphansToolResults(t *testing.T) {
	snap := Build(SessionSnapshot{
		SessionID: "ses_1", Objective: "x",
		Messages: []conv.Message{
			{Role: conv.RoleUser, Content: "run it"},
			{Role: conv.RoleAssistant, ToolCalls: []conv.ToolCall{{ID: "c1", Name: "run_bash", Arguments: `{"command":"go test ./..."}`}}},
			{Role: conv.RoleTool, ToolCallID: "c1", Name: "run_bash", Content: "tests passed"},
		},
	})
	pkg := Pack(snap, "m", 0, 0)
	var hasCall, hasResult bool
	for _, it := range pkg.Items {
		if strings.Contains(it.Text, "tool_call run_bash") {
			hasCall = true
		}
		if strings.Contains(it.Text, "tool_result for c1") {
			hasResult = true
		}
	}
	if !hasCall || !hasResult {
		t.Fatalf("pair not kept together: call=%v result=%v", hasCall, hasResult)
	}
	// Whatever the budget, a tool result never appears without its call.
	tiny := Pack(snap, "m", 25, 0)
	var tinyCall, tinyResult bool
	for _, it := range tiny.Items {
		if strings.Contains(it.Text, "tool_call run_bash") {
			tinyCall = true
		}
		if strings.Contains(it.Text, "tool_result for c1") {
			tinyResult = true
		}
	}
	if tinyResult && !tinyCall {
		t.Fatalf("orphaned tool result: %+v", tiny.Items)
	}
}

func TestPackDoesNotMutateSnapshot(t *testing.T) {
	msgs := []conv.Message{{Role: conv.RoleUser, Content: "hello"}}
	snap := Build(SessionSnapshot{SessionID: "s", Messages: msgs})
	before := snap.Messages[0].Content
	Pack(snap, "m", 10, 0)
	if snap.Messages[0].Content != before {
		t.Fatal("snapshot was mutated")
	}
	msgs[0].Content = "changed"
	if snap.Messages[0].Content != before {
		t.Fatal("snapshot shares backing storage with the caller")
	}
}

func TestPackWindowBeatsBudget(t *testing.T) {
	snap := Build(SessionSnapshot{Objective: "o", Messages: []conv.Message{{Role: conv.RoleUser, Content: strings.Repeat("x", 4000)}}})
	pkg := Pack(snap, "small-model", 100000, 500)
	if pkg.Budget != 500 {
		t.Fatalf("context window not enforced: %d", pkg.Budget)
	}
	if pkg.UsedTokens > 500 {
		t.Fatalf("window exceeded: %d", pkg.UsedTokens)
	}
}

func TestPackUnlimitedRetainsAll(t *testing.T) {
	var msgs []conv.Message
	for i := 0; i < 5; i++ {
		msgs = append(msgs, conv.Message{Role: conv.RoleUser, Content: "message"})
		msgs = append(msgs, conv.Message{Role: conv.RoleAssistant, Content: "answer"})
	}
	pkg := Pack(Build(SessionSnapshot{Objective: "all", Messages: msgs}), "m", 0, 0)
	if len(pkg.Excluded) != 0 || len(pkg.Summarized) != 0 {
		t.Fatalf("unlimited pack dropped content: %+v", pkg)
	}
	if pkg.UsedTokens == 0 {
		t.Fatal("no tokens counted")
	}
}

func TestCheckpointCarried(t *testing.T) {
	cp := &continuity.Checkpoint{Version: 3, TaskState: "Running", NextAction: "write tests", Decisions: []string{"use JWT"}}
	pkg := Pack(Build(SessionSnapshot{Objective: "o", Checkpoint: cp}), "m", 0, 0)
	found := false
	for _, it := range pkg.Items {
		if it.Source == "checkpoint" && strings.Contains(it.Text, "write tests") && strings.Contains(it.Text, "use JWT") {
			found = true
		}
	}
	if !found {
		t.Fatalf("checkpoint not carried: %+v", pkg.Items)
	}
	if NextVersion(0) != 1 || NextVersion(4) != 5 {
		t.Fatal("version sequencing wrong")
	}
}
