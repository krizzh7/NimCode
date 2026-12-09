package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Integration plan lifecycle.
const (
	PlanDraft              = "DRAFT"
	PlanAnalyzing          = "ANALYZING"
	PlanConflictsFound     = "CONFLICTS_FOUND"
	PlanAwaitingResolution = "AWAITING_RESOLUTION"
	PlanReady              = "READY_FOR_APPROVAL"
	PlanApproved           = "APPROVED"
	PlanApplying           = "APPLYING"
	PlanValidating         = "VALIDATING"
	PlanCompleted          = "COMPLETED"
	PlanFailed             = "FAILED"
	PlanCancelled          = "CANCELLED"
	PlanRolledBack         = "ROLLED_BACK"
	PlanNeedsManual        = "NEEDS_MANUAL_INTERVENTION"
)

// PlanChange is one proposed file change.
type PlanChange struct {
	Path        string
	Source      string
	Diff        string
	ContentHash string
}

// PlanConflict is an overlapping or duplicate change.
type PlanConflict struct {
	Path       string
	Sources    []string
	Reason     string
	Resolution string
}

// Approval binds a decision to one plan version.
type Approval struct {
	PlanID      string
	PlanVersion int
	ApprovedAt  time.Time
	ApprovedBy  string
	Outcome     string
}

// Plan is a versioned integration proposal.
type Plan struct {
	ID           string
	GroupID      string
	TargetBranch string
	Status       string
	Version      int
	Changes      []PlanChange
	Conflicts    []PlanConflict
	Approval     *Approval
	History      []string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Applier performs the real work for an approved plan.
type Applier interface {
	Apply(ctx context.Context, plan Plan) error
	Validate(ctx context.Context, plan Plan) error
	Rollback(ctx context.Context, plan Plan) error
}

// CreatePlan analyzes changes and stores a plan. Overlapping paths and
// identical changes from several sources become conflicts.
func (s *Store) CreatePlan(ctx context.Context, groupID, targetBranch string, changes []PlanChange) (*Plan, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	plan := &Plan{
		ID: newID("pln"), GroupID: g.ID, TargetBranch: targetBranch,
		Status: PlanReady, Version: 1, Changes: append([]PlanChange(nil), changes...),
		CreatedAt: time.Now().UTC(),
	}
	byPath := map[string][]PlanChange{}
	for _, ch := range changes {
		byPath[ch.Path] = append(byPath[ch.Path], ch)
	}
	var paths []string
	for path := range byPath {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		list := byPath[path]
		if len(list) < 2 {
			continue
		}
		sources := map[string]bool{}
		hashes := map[string]bool{}
		for _, ch := range list {
			sources[ch.Source] = true
			hashes[ch.ContentHash] = true
		}
		reason := "multiple sources modify the same file"
		if len(hashes) == 1 {
			reason = "identical change from multiple sources (possible duplicate implementation)"
		}
		plan.Conflicts = append(plan.Conflicts, PlanConflict{Path: path, Sources: sortedKeys(sources), Reason: reason})
	}
	if len(plan.Conflicts) > 0 {
		plan.Status = PlanConflictsFound
	}
	plan.History = append(plan.History, "created with "+fmt.Sprintf("%d change(s), %d conflict(s)", len(changes), len(plan.Conflicts)))
	if err := s.savePlan(ctx, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Store) savePlan(ctx context.Context, plan *Plan) error {
	plan.UpdatedAt = time.Now().UTC()
	payload, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO integration_plans(id,group_id,target_branch,status,version,payload,created_at,updated_at)
VALUES(?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET status=excluded.status, version=excluded.version, payload=excluded.payload, updated_at=excluded.updated_at`,
		plan.ID, plan.GroupID, plan.TargetBranch, plan.Status, plan.Version, string(payload), ts(plan.CreatedAt), ts(plan.UpdatedAt))
	return err
}

// GetPlan loads a plan.
func (s *Store) GetPlan(ctx context.Context, planID string) (*Plan, error) {
	row := s.db.QueryRowContext(ctx, `SELECT payload FROM integration_plans WHERE id=?`, planID)
	var payload string
	if err := row.Scan(&payload); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("integration plan %q not found", planID)
		}
		return nil, err
	}
	var plan Plan
	if err := json.Unmarshal([]byte(payload), &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}

// Plans lists a group's plans, newest first.
func (s *Store) Plans(ctx context.Context, groupID string) ([]Plan, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM integration_plans WHERE group_id=? ORDER BY created_at DESC`, g.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var plan Plan
		if err := json.Unmarshal([]byte(payload), &plan); err != nil {
			return nil, err
		}
		out = append(out, plan)
	}
	return out, rows.Err()
}

// ResolveConflict records a human resolution. Each resolution bumps the plan
// version, so an earlier approval no longer applies.
func (s *Store) ResolveConflict(ctx context.Context, planID, path, resolution string) (*Plan, error) {
	plan, err := s.GetPlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(resolution) == "" {
		return nil, errors.New("resolution is empty")
	}
	found := false
	unresolved := false
	for i := range plan.Conflicts {
		if plan.Conflicts[i].Path == path {
			plan.Conflicts[i].Resolution = resolution
			found = true
		}
		if plan.Conflicts[i].Resolution == "" {
			unresolved = true
		}
	}
	if !found {
		return nil, fmt.Errorf("no conflict for %q", path)
	}
	plan.Version++
	plan.Approval = nil
	if unresolved {
		plan.Status = PlanConflictsFound
	} else {
		plan.Status = PlanReady
	}
	plan.History = append(plan.History, fmt.Sprintf("conflict %s resolved (version %d): %s", path, plan.Version, resolution))
	if err := s.savePlan(ctx, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// ApprovePlan records approval bound to the current version.
func (s *Store) ApprovePlan(ctx context.Context, planID, approvedBy string) (*Plan, error) {
	plan, err := s.GetPlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	if plan.Status != PlanReady {
		return nil, fmt.Errorf("plan is %s, not %s", plan.Status, PlanReady)
	}
	now := time.Now().UTC()
	plan.Approval = &Approval{PlanID: plan.ID, PlanVersion: plan.Version, ApprovedAt: now, ApprovedBy: approvedBy}
	plan.Status = PlanApproved
	plan.History = append(plan.History, fmt.Sprintf("approved version %d by %s", plan.Version, approvedBy))
	if err := s.savePlan(ctx, plan); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO integration_approvals(id,plan_id,plan_version,approved_at,approved_by,outcome) VALUES(?,?,?,?,?,?)`,
		newID("apr"), plan.ID, plan.Version, ts(now), approvedBy, ""); err != nil {
		return nil, err
	}
	return plan, nil
}

// ExecutePlan applies an approved plan and validates it. A stale approval
// (plan changed after approval) is rejected. Apply or validation failure
// triggers rollback, and a failed rollback needs manual intervention.
func (s *Store) ExecutePlan(ctx context.Context, planID string, applier Applier) (*Plan, error) {
	if applier == nil {
		return nil, errors.New("no applier")
	}
	plan, err := s.GetPlan(ctx, planID)
	if err != nil {
		return nil, err
	}
	if plan.Status != PlanApproved || plan.Approval == nil {
		return plan, fmt.Errorf("plan %s is not approved (status %s)", plan.ID, plan.Status)
	}
	if plan.Approval.PlanVersion != plan.Version {
		return plan, fmt.Errorf("approval is stale: it covers version %d but the plan is version %d; approve the current plan", plan.Approval.PlanVersion, plan.Version)
	}
	plan.Status = PlanApplying
	plan.History = append(plan.History, "applying")
	if err := s.savePlan(ctx, plan); err != nil {
		return plan, err
	}
	fail := func(stage string, cause error) (*Plan, error) {
		plan.History = append(plan.History, stage+" failed: "+cause.Error())
		// Rollback must not inherit an expired command context.
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer rbCancel()
		if rbErr := applier.Rollback(rbCtx, *plan); rbErr != nil {
			plan.Status = PlanNeedsManual
			plan.History = append(plan.History, "rollback failed: "+rbErr.Error())
			_ = s.savePlan(rbCtx, plan)
			_ = s.recordOutcome(rbCtx, plan.ID, plan.Version, plan.Status)
			return plan, fmt.Errorf("%s failed: %w; rollback failed: %v; manual intervention required", stage, cause, rbErr)
		}
		plan.Status = PlanRolledBack
		plan.History = append(plan.History, "rolled back")
		_ = s.savePlan(rbCtx, plan)
		_ = s.recordOutcome(rbCtx, plan.ID, plan.Version, plan.Status)
		return plan, fmt.Errorf("%s failed: %w", stage, cause)
	}
	if err := applier.Apply(ctx, *plan); err != nil {
		return fail("apply", err)
	}
	plan.Status = PlanValidating
	_ = s.savePlan(ctx, plan)
	if err := applier.Validate(ctx, *plan); err != nil {
		return fail("validation", err)
	}
	plan.Status = PlanCompleted
	plan.History = append(plan.History, "completed")
	if err := s.savePlan(ctx, plan); err != nil {
		return plan, err
	}
	_ = s.recordOutcome(ctx, plan.ID, plan.Version, PlanCompleted)
	return plan, nil
}

func (s *Store) recordOutcome(ctx context.Context, planID string, version int, outcome string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE integration_approvals SET outcome=? WHERE plan_id=? AND plan_version=?`, outcome, planID, version)
	return err
}

// CancelPlan marks an unapplied plan cancelled.
func (s *Store) CancelPlan(ctx context.Context, planID string) error {
	plan, err := s.GetPlan(ctx, planID)
	if err != nil {
		return err
	}
	switch plan.Status {
	case PlanCompleted, PlanApplying, PlanValidating:
		return fmt.Errorf("plan is %s and cannot be cancelled", plan.Status)
	}
	plan.Status = PlanCancelled
	plan.History = append(plan.History, "cancelled")
	return s.savePlan(ctx, plan)
}
