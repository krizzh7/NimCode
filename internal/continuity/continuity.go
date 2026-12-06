// Package continuity persists structured session state so work survives
// restarts, compaction, provider switches, and crashes.
//
// Conversation history is not memory: checkpoints store the objective, task
// state, decisions, files, errors, and the exact next action. Shared project
// memory is provided by the existing trust-gated internal/memory store rather
// than duplicated here.
package continuity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Trust classifications, strongest first.
const (
	TrustUserConfirmed     = "user-confirmed"
	TrustSourceCodeDerived = "source-code-derived"
	TrustToolVerified      = "tool-verified"
	TrustAgentProposed     = "agent-proposed"
	TrustUnverified        = "unverified"
)

// Context priorities, 1 = most important.
const (
	PriorityUserRequest  = 1
	PriorityTask         = 2
	PrioritySecurity     = 3
	PriorityArchitecture = 4
	PriorityIntegration  = 5
	PrioritySession      = 6
	PriorityRecent       = 7
	PriorityHistory      = 8
)

// Checkpoint is a durable structured snapshot of a session's work.
type Checkpoint struct {
	ID                   string
	SessionID            string
	Alias                string
	Version              int
	Trust                string
	Objective            string
	TaskState            string
	Completed            []string
	Remaining            []string
	Decisions            []string
	FileChanges          []string
	Errors               []string
	OutstandingApprovals []string
	NextAction           string
	CreatedAt            time.Time
	ContentHash          string
}

// SessionMemory is the current working state of a session.
type SessionMemory struct {
	SessionID     string
	Objective     string
	CurrentTask   string
	Completed     []string
	Pending       []string
	Failed        []string
	OpenQuestions []string
	Decisions     []string
	Constraints   []string
	Files         []string
	LastState     string
	NextAction    string
	// LastIntegrationAt is the cursor for peer-message injection.
	LastIntegrationAt time.Time
	UpdatedAt         time.Time
}

// Conflict is a contradiction between two checkpoints. Both are preserved.
type Conflict struct {
	Field    string
	Previous string
	Current  string
	Note     string
}

// Store persists continuity records.
type Store struct{ db *sql.DB }

// Open opens or creates the continuity database.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, pragma := range []string{"PRAGMA journal_mode=WAL", "PRAGMA busy_timeout=5000", "PRAGMA foreign_keys=ON"} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, err
		}
	}
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS continuity_checkpoints (
  id TEXT PRIMARY KEY, session_id TEXT NOT NULL, alias TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL, trust TEXT NOT NULL, payload TEXT NOT NULL,
  content_hash TEXT NOT NULL, created_at TEXT NOT NULL,
  UNIQUE(session_id, version));
CREATE INDEX IF NOT EXISTS idx_continuity_session ON continuity_checkpoints(session_id, version DESC);
CREATE TABLE IF NOT EXISTS continuity_session_memory (
  session_id TEXT PRIMARY KEY, payload TEXT NOT NULL, updated_at TEXT NOT NULL);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func newID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("cp_%d", time.Now().UnixNano())
	}
	return "cp_" + hex.EncodeToString(b[:])
}

func hashOf(cp Checkpoint) string {
	payload := map[string]any{
		"objective": cp.Objective, "task_state": cp.TaskState,
		"completed": cp.Completed, "remaining": cp.Remaining,
		"decisions": cp.Decisions, "file_changes": cp.FileChanges,
		"errors": cp.Errors, "approvals": cp.OutstandingApprovals,
		"next_action": cp.NextAction,
	}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func validTrust(t string) bool {
	switch t {
	case TrustUserConfirmed, TrustSourceCodeDerived, TrustToolVerified, TrustAgentProposed, TrustUnverified:
		return true
	}
	return false
}

// SaveCheckpoint persists a checkpoint, assigning an ID, the next version for
// the session, a trust class, and a content hash.
func (s *Store) SaveCheckpoint(ctx context.Context, cp Checkpoint) (*Checkpoint, error) {
	if strings.TrimSpace(cp.SessionID) == "" {
		return nil, errors.New("session id is required")
	}
	if cp.ID == "" {
		cp.ID = newID()
	}
	if cp.Trust == "" {
		cp.Trust = TrustAgentProposed
	}
	if !validTrust(cp.Trust) {
		return nil, fmt.Errorf("invalid trust classification %q", cp.Trust)
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = time.Now().UTC()
	}
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0)+1 FROM continuity_checkpoints WHERE session_id=?`, cp.SessionID).Scan(&cp.Version)
	if err != nil {
		return nil, err
	}
	cp.ContentHash = hashOf(cp)
	payload, err := json.Marshal(cp)
	if err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO continuity_checkpoints(id,session_id,alias,version,trust,payload,content_hash,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		cp.ID, cp.SessionID, cp.Alias, cp.Version, cp.Trust, string(payload), cp.ContentHash, cp.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	return &cp, nil
}

// Latest returns the newest checkpoint for a session.
func (s *Store) Latest(ctx context.Context, sessionID string) (*Checkpoint, error) {
	row := s.db.QueryRowContext(ctx, `SELECT payload FROM continuity_checkpoints WHERE session_id=? ORDER BY version DESC LIMIT 1`, sessionID)
	var payload string
	if err := row.Scan(&payload); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var cp Checkpoint
	if err := json.Unmarshal([]byte(payload), &cp); err != nil {
		return nil, err
	}
	return &cp, nil
}

// History returns checkpoints newest first.
func (s *Store) History(ctx context.Context, sessionID string, limit int) ([]Checkpoint, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM continuity_checkpoints WHERE session_id=? ORDER BY version DESC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Checkpoint
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		var cp Checkpoint
		if err := json.Unmarshal([]byte(payload), &cp); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

// Restore returns the latest checkpoint and whether it represents interrupted
// work. It never re-runs anything: callers must confirm destructive or
// non-idempotent operations with the user.
func (s *Store) Restore(ctx context.Context, sessionID string) (cp *Checkpoint, interrupted bool, err error) {
	cp, err = s.Latest(ctx, sessionID)
	if err != nil || cp == nil {
		return cp, false, err
	}
	state := strings.ToLower(cp.TaskState)
	interrupted = strings.Contains(state, "running") || strings.Contains(state, "interrupted") || len(cp.OutstandingApprovals) > 0
	return cp, interrupted, nil
}

// SetSessionMemory upserts the current working state.
func (s *Store) SetSessionMemory(ctx context.Context, mem SessionMemory) error {
	if strings.TrimSpace(mem.SessionID) == "" {
		return errors.New("session id is required")
	}
	mem.UpdatedAt = time.Now().UTC()
	payload, err := json.Marshal(mem)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO continuity_session_memory(session_id,payload,updated_at) VALUES(?,?,?)
ON CONFLICT(session_id) DO UPDATE SET payload=excluded.payload, updated_at=excluded.updated_at`,
		mem.SessionID, string(payload), mem.UpdatedAt.Format(time.RFC3339Nano))
	return err
}

// SessionMemory loads a session's working state.
func (s *Store) SessionMemory(ctx context.Context, sessionID string) (*SessionMemory, error) {
	row := s.db.QueryRowContext(ctx, `SELECT payload FROM continuity_session_memory WHERE session_id=?`, sessionID)
	var payload string
	if err := row.Scan(&payload); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var mem SessionMemory
	if err := json.Unmarshal([]byte(payload), &mem); err != nil {
		return nil, err
	}
	return &mem, nil
}

// DetectConflicts compares two checkpoints. Both remain stored; the note says
// resolution is manual. Task-state progression alone is not a conflict.
func DetectConflicts(prev, next Checkpoint) []Conflict {
	var out []Conflict
	add := func(field, a, b string) {
		if strings.TrimSpace(a) != "" && strings.TrimSpace(b) != "" && a != b {
			out = append(out, Conflict{Field: field, Previous: a, Current: b, Note: "both versions preserved; resolve manually"})
		}
	}
	add("objective", prev.Objective, next.Objective)
	add("next_action", prev.NextAction, next.NextAction)
	if len(prev.Decisions) > 0 && len(next.Decisions) > 0 && strings.Join(prev.Decisions, "\n") != strings.Join(next.Decisions, "\n") {
		out = append(out, Conflict{
			Field: "decisions", Previous: strings.Join(prev.Decisions, "; "), Current: strings.Join(next.Decisions, "; "),
			Note: "both decision sets preserved; resolve manually",
		})
	}
	return out
}

// ContextItem is a candidate for the model context.
type ContextItem struct {
	Text     string
	Source   string
	Priority int
}

// BuildContext assembles the highest-priority items within a token budget
// (approximate: 4 bytes per token). Items are stable-sorted by priority.
// A partially fitting item is truncated; lower-priority items are dropped.
func BuildContext(items []ContextItem, budgetTokens int) (string, int) {
	ordered := append([]ContextItem(nil), items...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Priority < ordered[j].Priority })
	var b strings.Builder
	used := 0
	for _, it := range ordered {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		tokens := len(text)/4 + 1
		if budgetTokens > 0 {
			remaining := budgetTokens - used
			if remaining <= 4 {
				break
			}
			if tokens > remaining {
				// Only a useful portion is worth including; otherwise drop the
				// item rather than filling the budget with a fragment.
				if remaining*2 < tokens {
					break
				}
				maxBytes := remaining*4 - 8
				if maxBytes < 32 {
					break
				}
				text = text[:maxBytes] + "\n... (truncated)"
				tokens = remaining
			}
		}
		fmt.Fprintf(&b, "### %s\n%s\n\n", it.Source, text)
		used += tokens
	}
	return strings.TrimRight(b.String(), "\n"), used
}
