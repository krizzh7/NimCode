package integration

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func planSetup(t *testing.T) (*Store, context.Context) {
	t.Helper()
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateGroup(ctx, "team", "/ws"); err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

func changes() []PlanChange {
	return []PlanChange{
		{Path: "a.go", Source: "session-1", Diff: "+a", ContentHash: "h1"},
		{Path: "b.go", Source: "session-1", Diff: "+b", ContentHash: "h2"},
		{Path: "a.go", Source: "session-2", Diff: "+a2", ContentHash: "h3"},
	}
}

func TestPlanConflictAndApprovalLifecycle(t *testing.T) {
	s, ctx := planSetup(t)
	plan, err := s.CreatePlan(ctx, "team", "master", changes())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != PlanConflictsFound || len(plan.Conflicts) != 1 || plan.Conflicts[0].Path != "a.go" {
		t.Fatalf("plan: %+v", plan)
	}
	if _, err := s.ApprovePlan(ctx, plan.ID, "user"); err == nil {
		t.Fatal("plan with conflicts was approved")
	}
	plan, err = s.ResolveConflict(ctx, plan.ID, "a.go", "keep both hunks")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != PlanReady || plan.Version != 2 || plan.Approval != nil {
		t.Fatalf("after resolution: %+v", plan)
	}
	plan, err = s.ApprovePlan(ctx, plan.ID, "user")
	if err != nil || plan.Status != PlanApproved || plan.Approval.PlanVersion != 2 {
		t.Fatalf("approval: %+v %v", plan, err)
	}
	ap := &fakeApplier{}
	plan, err = s.ExecutePlan(ctx, plan.ID, ap)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != PlanCompleted || ap.applied != 1 || ap.validated != 1 || ap.rolledBack != 0 {
		t.Fatalf("execution: %+v %+v", plan, ap)
	}
	loaded, err := s.GetPlan(ctx, plan.ID)
	if err != nil || loaded.Status != PlanCompleted || len(loaded.History) < 4 {
		t.Fatalf("persisted: %+v %v", loaded, err)
	}
	var outcome string
	s.db.QueryRow(`SELECT outcome FROM integration_approvals WHERE plan_id=?`, plan.ID).Scan(&outcome)
	if outcome != PlanCompleted {
		t.Fatalf("approval outcome: %q", outcome)
	}
}

func TestStaleApprovalRejected(t *testing.T) {
	s, ctx := planSetup(t)
	plan, _ := s.CreatePlan(ctx, "team", "master", []PlanChange{
		{Path: "a.go", Source: "s1", ContentHash: "1"},
		{Path: "a.go", Source: "s2", ContentHash: "2"},
	})
	if _, err := s.ResolveConflict(ctx, plan.ID, "a.go", "first resolution"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApprovePlan(ctx, plan.ID, "user"); err != nil {
		t.Fatal(err)
	}
	// Revising the plan after approval bumps the version and clears approval.
	plan, err := s.ResolveConflict(ctx, plan.ID, "a.go", "revised resolution")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Approval != nil {
		t.Fatal("approval survived a plan revision")
	}
	ap := &fakeApplier{}
	if _, err := s.ExecutePlan(ctx, plan.ID, ap); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Fatalf("unapproved revision executed: %v", err)
	}
	// A persisted approval for an older version cannot bypass the binding.
	plan.Status = PlanApproved
	plan.Approval = &Approval{PlanID: plan.ID, PlanVersion: plan.Version - 1}
	if err := s.savePlan(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecutePlan(ctx, plan.ID, ap); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale approval accepted: %v", err)
	}
	if ap.applied != 0 {
		t.Fatal("stale plan was applied")
	}
}

func TestApplyAndValidationFailuresRollBack(t *testing.T) {
	s, ctx := planSetup(t)
	plan, _ := s.CreatePlan(ctx, "team", "master", []PlanChange{{Path: "a.go", Source: "s", ContentHash: "h"}})
	s.ApprovePlan(ctx, plan.ID, "user")
	ap := &fakeApplier{applyErr: errors.New("disk full")}
	got, err := s.ExecutePlan(ctx, plan.ID, ap)
	if err == nil || got.Status != PlanRolledBack || ap.rolledBack != 1 {
		t.Fatalf("apply failure: %+v %v rollback=%d", got, err, ap.rolledBack)
	}

	plan2, _ := s.CreatePlan(ctx, "team", "master", []PlanChange{{Path: "b.go", Source: "s", ContentHash: "h"}})
	s.ApprovePlan(ctx, plan2.ID, "user")
	ap2 := &fakeApplier{validateErr: errors.New("tests failed")}
	got2, err := s.ExecutePlan(ctx, plan2.ID, ap2)
	if err == nil || got2.Status != PlanRolledBack || ap2.applied != 1 || ap2.rolledBack != 1 {
		t.Fatalf("validation failure: %+v %v %+v", got2, err, ap2)
	}
}

func TestRollbackFailureNeedsManualIntervention(t *testing.T) {
	s, ctx := planSetup(t)
	plan, _ := s.CreatePlan(ctx, "team", "master", []PlanChange{{Path: "a.go", Source: "s", ContentHash: "h"}})
	s.ApprovePlan(ctx, plan.ID, "user")
	ap := &fakeApplier{applyErr: errors.New("boom"), rollbackErr: errors.New("cannot restore")}
	got, err := s.ExecutePlan(ctx, plan.ID, ap)
	if err == nil || got.Status != PlanNeedsManual {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestDuplicateDetectionAndCancel(t *testing.T) {
	s, ctx := planSetup(t)
	plan, _ := s.CreatePlan(ctx, "team", "master", []PlanChange{
		{Path: "a.go", Source: "s1", ContentHash: "same"},
		{Path: "a.go", Source: "s2", ContentHash: "same"},
	})
	if len(plan.Conflicts) != 1 || !strings.Contains(plan.Conflicts[0].Reason, "duplicate") {
		t.Fatalf("conflicts: %+v", plan.Conflicts)
	}
	if err := s.CancelPlan(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetPlan(ctx, plan.ID)
	if got.Status != PlanCancelled {
		t.Fatalf("status: %s", got.Status)
	}
}

func TestPlanPersistenceAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "i.db")
	s, _ := Open(path)
	ctx := context.Background()
	s.CreateGroup(ctx, "team", "/ws")
	plan, _ := s.CreatePlan(ctx, "team", "master", []PlanChange{{Path: "a.go", Source: "s", ContentHash: "h"}})
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.GetPlan(ctx, plan.ID)
	if err != nil || got.Status != PlanReady || got.Version != 1 {
		t.Fatalf("reopen: %+v %v", got, err)
	}
	list, _ := s2.Plans(ctx, "team")
	if len(list) != 1 {
		t.Fatalf("list: %+v", list)
	}
}

type fakeApplier struct {
	applied, validated, rolledBack     int
	applyErr, validateErr, rollbackErr error
}

func (f *fakeApplier) Apply(context.Context, Plan) error {
	f.applied++
	return f.applyErr
}
func (f *fakeApplier) Validate(context.Context, Plan) error {
	f.validated++
	return f.validateErr
}
func (f *fakeApplier) Rollback(context.Context, Plan) error {
	f.rolledBack++
	return f.rollbackErr
}
