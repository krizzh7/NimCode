package app

import (
	"context"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/permissions"
)

func TestSwitchModelReportsContextRetention(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.Cfg.ContextBudget = 120
	var hist []conv.Message
	for i := 0; i < 10; i++ {
		hist = append(hist,
			conv.Message{Role: conv.RoleUser, Content: strings.Repeat("question ", 60)},
			conv.Message{Role: conv.RoleAssistant, Content: strings.Repeat("answer ", 60)})
	}
	a.Agent.LoadHistory(hist)
	before := len(a.Agent.History())
	pkg, err := a.SwitchModelWithContext(context.Background(), "target-model")
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Budget != 120 || pkg.UsedTokens > 120 {
		t.Fatalf("budget not enforced: %+v", pkg)
	}
	if len(pkg.Excluded) == 0 && len(pkg.Summarized) == 0 {
		t.Fatalf("nothing reported as dropped: %+v", pkg)
	}
	if a.Cfg.Model != "target-model" || a.Session.Model != "target-model" {
		t.Fatalf("model not switched: cfg=%s session=%s", a.Cfg.Model, a.Session.Model)
	}
	if len(a.Agent.History()) != before {
		t.Fatal("switching models discarded the conversation")
	}
}

func TestForkSessionIndependent(t *testing.T) {
	srv := mockServer(t,
		`{"choices":[{"delta":{"content":"first answer"},"finish_reason":"stop"}]}`,
		`{"choices":[{"delta":{"content":"second answer"},"finish_reason":"stop"}]}`,
	)
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if err := a.Send(ctx, "first question", nil); err != nil {
		t.Fatal(err)
	}
	orig := a.Session
	origMsgs, _ := a.Store.Messages(ctx, orig.ID)
	fork, msgs, err := a.ForkSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fork.ID == orig.ID || fork.Alias == orig.Alias {
		t.Fatalf("fork shares identity: %+v vs %+v", fork, orig)
	}
	if len(msgs) != len(origMsgs) || len(msgs) == 0 {
		t.Fatalf("fork context: %d vs %d", len(msgs), len(origMsgs))
	}
	if err := a.Send(ctx, "second question", nil); err != nil {
		t.Fatal(err)
	}
	forkMsgs, _ := a.Store.Messages(ctx, fork.ID)
	stillOrig, _ := a.Store.Messages(ctx, orig.ID)
	if len(stillOrig) != len(origMsgs) {
		t.Fatalf("original session changed: %d vs %d", len(stillOrig), len(origMsgs))
	}
	if len(forkMsgs) <= len(msgs) {
		t.Fatalf("fork did not continue independently: %d", len(forkMsgs))
	}
}
