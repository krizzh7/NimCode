package integration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// DefaultReservationTTL bounds how long a session may hold a file.
const DefaultReservationTTL = 10 * time.Minute

// Reservation is a session's exclusive claim on a workspace file.
type Reservation struct {
	GroupID     string
	Path        string
	SessionID   string
	AcquiredAt  time.Time
	ExpiresAt   time.Time
	ContentHash string
}

// Activity is one recorded file event.
type Activity struct {
	ID        string
	GroupID   string
	SessionID string
	Path      string
	Action    string
	Detail    string
	CreatedAt time.Time
}

// cleanRelPath enforces workspace-relative paths.
func cleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(filepath.ToSlash(p))
	if p == "" {
		return "", errors.New("path is empty")
	}
	if filepath.IsAbs(filepath.FromSlash(p)) || strings.HasPrefix(p, "/") {
		return "", errors.New("path must be relative to the workspace")
	}
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(p)), "./")
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("path escapes the workspace")
	}
	return clean, nil
}

// Reserve claims a file for a session, extending an existing claim. A file
// held by another session is a conflict; expired claims are reclaimed first.
func (s *Store) Reserve(ctx context.Context, groupID, sessionID, filePath string, ttl time.Duration) (*Reservation, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if g.Status == StatusClosed {
		return nil, fmt.Errorf("integration group %q is closed", g.Name)
	}
	ok, err := s.isMember(ctx, g.ID, sessionID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("session %q is not a member of %q", sessionID, g.Name)
	}
	rel, err := cleanRelPath(filePath)
	if err != nil {
		return nil, err
	}
	if ttl <= 0 {
		ttl = DefaultReservationTTL
	}
	if ttl > time.Hour {
		ttl = time.Hour
	}
	now := time.Now().UTC()
	if _, err := s.ExpireReservations(ctx, now); err != nil {
		return nil, err
	}
	var holder string
	var expires int64
	var acquired, hash string
	err = s.db.QueryRowContext(ctx, `SELECT session_id, expires_at, acquired_at, content_hash FROM file_reservations WHERE group_id=? AND path=?`, g.ID, rel).Scan(&holder, &expires, &acquired, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && holder != sessionID {
		return nil, fmt.Errorf("file %s is reserved by %s until %s", rel, holder, time.Unix(0, expires).UTC().Format(time.RFC3339))
	}
	if err == nil {
		acquiredAt, _ := time.Parse(time.RFC3339Nano, acquired)
		r := &Reservation{GroupID: g.ID, Path: rel, SessionID: sessionID, AcquiredAt: acquiredAt, ExpiresAt: now.Add(ttl), ContentHash: hash}
		_, uerr := s.db.ExecContext(ctx, `UPDATE file_reservations SET expires_at=? WHERE group_id=? AND path=?`, r.ExpiresAt.UnixNano(), g.ID, rel)
		return r, uerr
	}
	r := &Reservation{GroupID: g.ID, Path: rel, SessionID: sessionID, AcquiredAt: now, ExpiresAt: now.Add(ttl)}
	_, err = s.db.ExecContext(ctx, `INSERT INTO file_reservations(group_id,path,session_id,acquired_at,expires_at,content_hash) VALUES(?,?,?,?,?,?)`,
		r.GroupID, r.Path, r.SessionID, ts(r.AcquiredAt), r.ExpiresAt.UnixNano(), "")
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Release drops a reservation held by the session.
func (s *Store) Release(ctx context.Context, groupID, sessionID, filePath string) error {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return err
	}
	rel, err := cleanRelPath(filePath)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM file_reservations WHERE group_id=? AND path=? AND session_id=?`, g.ID, rel, sessionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no reservation for %s held by %s", rel, sessionID)
	}
	return nil
}

// ReleaseAll drops every reservation held by a session (disconnect or crash).
func (s *Store) ReleaseAll(ctx context.Context, sessionID string) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM file_reservations WHERE session_id=?`, sessionID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// Reservations lists a group's live reservations, reclaiming expired ones.
func (s *Store) Reservations(ctx context.Context, groupID string) ([]Reservation, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if _, err := s.ExpireReservations(ctx, time.Now().UTC()); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT group_id,path,session_id,acquired_at,expires_at,content_hash FROM file_reservations WHERE group_id=? ORDER BY path`, g.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reservation
	for rows.Next() {
		var r Reservation
		var acquired string
		var expires int64
		if err := rows.Scan(&r.GroupID, &r.Path, &r.SessionID, &acquired, &expires, &r.ContentHash); err != nil {
			return nil, err
		}
		r.AcquiredAt, _ = time.Parse(time.RFC3339Nano, acquired)
		r.ExpiresAt = time.Unix(0, expires)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExpireReservations removes claims whose lease has passed.
func (s *Store) ExpireReservations(ctx context.Context, now time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM file_reservations WHERE expires_at <= ?`, now.UnixNano())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// SetContentHash records the file content seen by the reserving session.
func (s *Store) SetContentHash(ctx context.Context, groupID, sessionID, filePath, hash string) error {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return err
	}
	rel, err := cleanRelPath(filePath)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE file_reservations SET content_hash=? WHERE group_id=? AND path=? AND session_id=?`, hash, g.ID, rel, sessionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no reservation for %s held by %s", rel, sessionID)
	}
	return nil
}

// CheckWrite verifies that the session owns the reservation and that the file
// has not changed since it was recorded.
func (s *Store) CheckWrite(ctx context.Context, groupID, sessionID, filePath, currentHash string) error {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return err
	}
	rel, err := cleanRelPath(filePath)
	if err != nil {
		return err
	}
	var holder, hash string
	err = s.db.QueryRowContext(ctx, `SELECT session_id, content_hash FROM file_reservations WHERE group_id=? AND path=?`, g.ID, rel).Scan(&holder, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no reservation for %s; reserve the file first", rel)
	}
	if err != nil {
		return err
	}
	if holder != sessionID {
		return fmt.Errorf("conflict: %s is reserved by %s", rel, holder)
	}
	if hash != "" && currentHash != "" && hash != currentHash {
		return fmt.Errorf("conflict: %s changed since it was reserved; re-read it before writing", rel)
	}
	return nil
}

// RecordActivity appends a file event for the group feed.
func (s *Store) RecordActivity(ctx context.Context, groupID, sessionID, filePath, action, detail string) error {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return err
	}
	rel, err := cleanRelPath(filePath)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO file_activity(id,group_id,session_id,path,action,detail,created_at) VALUES(?,?,?,?,?,?,?)`,
		newID("act"), g.ID, sessionID, rel, action, detail, ts(time.Now().UTC()))
	return err
}

// Activity lists recent file events.
func (s *Store) Activity(ctx context.Context, groupID string, limit int) ([]Activity, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,group_id,session_id,path,action,detail,created_at FROM file_activity WHERE group_id=? ORDER BY created_at DESC LIMIT ?`, g.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Activity
	for rows.Next() {
		var act Activity
		var created string
		if err := rows.Scan(&act.ID, &act.GroupID, &act.SessionID, &act.Path, &act.Action, &act.Detail, &created); err != nil {
			return nil, err
		}
		act.CreatedAt = parseTS(created)
		out = append(out, act)
	}
	return out, rows.Err()
}
