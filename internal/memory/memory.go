// Package memory stores durable project knowledge.
//
// Entries carry provenance, timestamps, and confidence. Model-generated
// entries are recorded as proposals with capped confidence and are never fed
// back into model context until a human confirms them.
package memory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Kind classifies an entry.
type Kind string

const (
	KindDecision    Kind = "decision"
	KindConvention  Kind = "convention"
	KindDependency  Kind = "dependency"
	KindInstruction Kind = "instruction"
	KindTaskSummary Kind = "task_summary"
	KindIssue       Kind = "issue"
)

// Kinds lists every supported kind.
var Kinds = []Kind{KindDecision, KindConvention, KindDependency, KindInstruction, KindTaskSummary, KindIssue}

// ValidKind reports whether k is supported.
func ValidKind(k Kind) bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Status is the trust state of an entry.
type Status string

const (
	StatusProposed  Status = "proposed"
	StatusConfirmed Status = "confirmed"
	StatusRejected  Status = "rejected"
)

// Entry is one piece of project knowledge.
type Entry struct {
	ID         string
	Kind       Kind
	Content    string
	Provenance string  // who or what produced it: user, agent, file, session id
	Source     string  // finer origin, e.g. session:ses_123 or orchestra:reviewer
	Confidence float64 // 0..1
	Status     Status
	Tags       []string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Store is the SQLite-backed memory database.
type Store struct {
	db *sql.DB
}

// Open opens or creates the memory database.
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
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON;`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS memories (
  id         TEXT PRIMARY KEY,
  kind       TEXT NOT NULL,
  content    TEXT NOT NULL,
  provenance TEXT NOT NULL DEFAULT '',
  source     TEXT NOT NULL DEFAULT '',
  confidence REAL NOT NULL DEFAULT 0.5,
  status     TEXT NOT NULL DEFAULT 'proposed',
  tags       TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memories_status ON memories(status);
CREATE INDEX IF NOT EXISTS idx_memories_kind ON memories(kind);`); err != nil {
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
		return fmt.Sprintf("mem_%d", time.Now().UnixNano())
	}
	return "mem_" + hex.EncodeToString(b[:])
}

func clamp(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Add stores an entry. A zero status becomes proposed; a zero confidence
// becomes 0.5.
func (s *Store) Add(ctx context.Context, e Entry) (*Entry, error) {
	if !ValidKind(e.Kind) {
		return nil, fmt.Errorf("invalid memory kind %q", e.Kind)
	}
	if strings.TrimSpace(e.Content) == "" {
		return nil, errors.New("memory content is empty")
	}
	if e.ID == "" {
		e.ID = newID()
	}
	if e.Status == "" {
		e.Status = StatusProposed
	}
	if e.Confidence == 0 {
		e.Confidence = 0.5
	}
	e.Confidence = clamp(e.Confidence)
	now := time.Now().UTC()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = now
	}
	e.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `INSERT INTO memories
(id, kind, content, provenance, source, confidence, status, tags, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.Kind, e.Content, e.Provenance, e.Source, e.Confidence, e.Status,
		strings.Join(e.Tags, ","), e.CreatedAt.Format(time.RFC3339Nano), e.UpdatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	return &e, nil
}

// ProposeFromModel records model-generated knowledge as an untrusted
// proposal. Confidence is capped so it can never outrank confirmed entries,
// and the status is always proposed.
func (s *Store) ProposeFromModel(ctx context.Context, kind Kind, content, provenance, source string, confidence float64) (*Entry, error) {
	if confidence > 0.5 {
		confidence = 0.5
	}
	return s.Add(ctx, Entry{
		Kind: kind, Content: content, Provenance: provenance, Source: source,
		Confidence: confidence, Status: StatusProposed,
	})
}

// Confirm marks an entry as trusted.
func (s *Store) Confirm(ctx context.Context, id string) error {
	return s.setStatus(ctx, id, StatusConfirmed)
}

// Reject marks an entry as rejected.
func (s *Store) Reject(ctx context.Context, id string) error {
	return s.setStatus(ctx, id, StatusRejected)
}

func (s *Store) setStatus(ctx context.Context, id string, st Status) error {
	res, err := s.db.ExecContext(ctx, `UPDATE memories SET status=?, updated_at=? WHERE id=?`, st, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("memory %s not found", id)
	}
	return nil
}

// Correct updates the content and confidence of an entry and marks it
// confirmed, since a human made the correction.
func (s *Store) Correct(ctx context.Context, id, content string, confidence float64) error {
	content = strings.TrimSpace(content)
	if content == "" {
		return errors.New("memory content is empty")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE memories SET content=?, confidence=?, status=?, updated_at=? WHERE id=?`,
		content, clamp(confidence), StatusConfirmed, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("memory %s not found", id)
	}
	return nil
}

// Delete removes an entry.
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM memories WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("memory %s not found", id)
	}
	return nil
}

// Filter narrows a listing.
type Filter struct {
	Kind   Kind
	Status Status
	Limit  int
}

// List returns entries matching filter, newest first.
func (s *Store) List(ctx context.Context, f Filter) ([]Entry, error) {
	q := `SELECT id, kind, content, provenance, source, confidence, status, tags, created_at, updated_at FROM memories`
	var where []string
	var args []any
	if f.Kind != "" {
		where = append(where, "kind=?")
		args = append(args, f.Kind)
	}
	if f.Status != "" {
		where = append(where, "status=?")
		args = append(args, f.Status)
	}
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY updated_at DESC"
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// Search finds entries whose content, tags, or provenance contain query.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 20
	}
	like := "%" + query + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, content, provenance, source, confidence, status, tags, created_at, updated_at
FROM memories WHERE content LIKE ? OR tags LIKE ? OR provenance LIKE ? ORDER BY updated_at DESC LIMIT ?`,
		like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// Confirmed returns trusted entries ordered by confidence and recency.
func (s *Store) Confirmed(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = 20
	}
	list, err := s.List(ctx, Filter{Status: StatusConfirmed, Limit: limit * 3})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Confidence != list[j].Confidence {
			return list[i].Confidence > list[j].Confidence
		}
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	if len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

// ContextText renders confirmed memories for a system prompt, bounded by
// maxChars. Proposed entries are never included.
func (s *Store) ContextText(ctx context.Context, maxChars int) (string, error) {
	if maxChars <= 0 {
		maxChars = 2000
	}
	list, err := s.Confirmed(ctx, 30)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("Project memory (human-confirmed; trust it over guesses, but verify against the code):\n")
	for _, e := range list {
		line := fmt.Sprintf("- [%s] %s\n", e.Kind, strings.TrimSpace(e.Content))
		if b.Len()+len(line) > maxChars {
			break
		}
		b.WriteString(line)
	}
	if b.Len() == len("Project memory (human-confirmed; trust it over guesses, but verify against the code):\n") {
		return "", nil
	}
	return b.String(), nil
}

// Counts returns the number of entries per status.
func (s *Store) Counts(ctx context.Context) (confirmed, proposed int, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM memories GROUP BY status`)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return 0, 0, err
		}
		switch Status(st) {
		case StatusConfirmed:
			confirmed = n
		case StatusProposed:
			proposed = n
		}
	}
	return confirmed, proposed, rows.Err()
}

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (*Entry, error) {
	var e Entry
	var tags, created, updated string
	if err := row.Scan(&e.ID, &e.Kind, &e.Content, &e.Provenance, &e.Source, &e.Confidence, &e.Status, &tags, &created, &updated); err != nil {
		return nil, err
	}
	if tags != "" {
		e.Tags = strings.Split(tags, ",")
	}
	e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	e.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return &e, nil
}
