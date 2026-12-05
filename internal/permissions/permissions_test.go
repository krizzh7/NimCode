package permissions

import (
	"context"
	"testing"
)

func TestReadOnlyDeniesWrite(t *testing.T) {
	e := NewEngine()
	e.SetMode(ModePlan)
	choice, err := e.Decide(context.Background(), Request{Tool: "write_file", Class: ClassWrite}, PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	if choice != ChoiceDeny {
		t.Fatalf("got %s", choice)
	}
}

func TestAutoDoesNotApproveDestructive(t *testing.T) {
	e := NewEngine()
	e.SetAuto(true)
	choice, err := e.Decide(context.Background(), Request{
		Tool: "run_bash", Class: ClassExec, Command: "rm -rf ./build", Destructive: true,
	}, PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	if choice != ChoiceDeny {
		t.Fatalf("destructive was approved: %s", choice)
	}
}

func TestAutoAllowsWrite(t *testing.T) {
	e := NewEngine()
	e.SetAuto(true)
	choice, err := e.Decide(context.Background(), Request{Tool: "write_file", Class: ClassWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if choice != ChoiceAllowOnce {
		t.Fatalf("got %s", choice)
	}
}

func TestSessionGrant(t *testing.T) {
	e := NewEngine()
	e.AllowSession(SessionKey(Request{Tool: "edit_file", Class: ClassWrite}))
	choice, err := e.Decide(context.Background(), Request{Tool: "edit_file", Class: ClassWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !Allowed(choice) {
		t.Fatalf("got %s", choice)
	}
}

func TestAskDeniesWithoutApproverGrant(t *testing.T) {
	e := NewEngine()
	choice, err := e.Decide(context.Background(), Request{Tool: "run_bash", Class: ClassExec, Command: "ls"}, PolicyApprover{})
	if err != nil {
		t.Fatal(err)
	}
	if choice != ChoiceDeny {
		t.Fatalf("got %s", choice)
	}
}

func TestDestructiveDetection(t *testing.T) {
	if !IsDestructiveCommand("rm -rf /tmp/x") {
		t.Fatal("expected destructive")
	}
	if IsDestructiveCommand("go test ./...") {
		t.Fatal("go test is not destructive")
	}
}

type scripted struct{ choice Choice }

func (s scripted) Approve(context.Context, Request) (Choice, error) { return s.choice, nil }

func TestAllowSessionRememberedFromApprover(t *testing.T) {
	e := NewEngine()
	req := Request{Tool: "run_bash", Class: ClassExec, Command: "go test"}
	choice, err := e.Decide(context.Background(), req, scripted{choice: ChoiceAllowSession})
	if err != nil {
		t.Fatal(err)
	}
	if choice != ChoiceAllowSession {
		t.Fatalf("got %s", choice)
	}
	choice, err = e.Decide(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !Allowed(choice) {
		t.Fatalf("session grant missing: %s", choice)
	}
	other := Request{Tool: "run_bash", Class: ClassExec, Command: "go fmt"}
	choice, err = e.Decide(context.Background(), other, PolicyApprover{})
	if err != nil || choice != ChoiceDeny {
		t.Fatalf("different command should still ask, got %s %v", choice, err)
	}
}
