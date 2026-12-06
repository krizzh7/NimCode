// Package integration coordinates multiple NimCode sessions in shared groups.
//
// Messages are persisted and routed explicitly. They are untrusted input:
// nothing here grants tool permissions, and the caller must never treat a
// peer message as authorization.
package integration

import (
	"context"
	"crypto/rand"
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

// Group statuses.
const (
	StatusActive = "active"
	StatusPaused = "paused"
	StatusClosed = "closed"
)

// Task statuses.
var TaskStatuses = []string{"Pending", "Running", "Blocked", "Completed", "Failed", "Cancelled"}

// Group is an integration group.
type Group struct {
	ID        string
	Name      string
	Workspace string
	Status    string
	CreatedAt time.Time
}

// Member is a session in a group.
type Member struct {
	GroupID   string
	SessionID string
	Alias     string
	Role      string
	JoinedAt  time.Time
}

// Message is one routed inter-session message.
type Message struct {
	ID        string
	GroupID   string
	From      string
	To        string // empty means broadcast
	Kind      string
	Content   string
	CreatedAt time.Time
}

// Task is a delegated unit of work.
type Task struct {
	ID          string
	GroupID     string
	Title       string
	Description string
	Assignee    string
	Status      string
	DependsOn   []string
	Priority    int
	Report      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Store persists integration state in SQLite.
type Store struct{ db *sql.DB }

// Open opens or creates the database at path.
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
CREATE TABLE IF NOT EXISTS integration_groups (
  id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, workspace TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'active', created_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS integration_members (
  group_id TEXT NOT NULL REFERENCES integration_groups(id) ON DELETE CASCADE,
  session_id TEXT NOT NULL, alias TEXT NOT NULL DEFAULT '', role TEXT NOT NULL DEFAULT '',
  joined_at TEXT NOT NULL, PRIMARY KEY (group_id, session_id));
CREATE TABLE IF NOT EXISTS integration_messages (
  id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES integration_groups(id) ON DELETE CASCADE,
  sender TEXT NOT NULL, recipient TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL DEFAULT 'direct',
  content TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_integration_messages ON integration_messages(group_id, created_at);
CREATE TABLE IF NOT EXISTS integration_tasks (
  id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES integration_groups(id) ON DELETE CASCADE,
  title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', assignee TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'Pending', depends_on TEXT NOT NULL DEFAULT '[]',
  priority INTEGER NOT NULL DEFAULT 0, report TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_integration_tasks ON integration_tasks(group_id, status);
CREATE TABLE IF NOT EXISTS file_reservations (
  group_id TEXT NOT NULL, path TEXT NOT NULL, session_id TEXT NOT NULL,
  acquired_at TEXT NOT NULL, expires_at INTEGER NOT NULL,
  content_hash TEXT NOT NULL DEFAULT '', PRIMARY KEY (group_id, path));
CREATE TABLE IF NOT EXISTS file_activity (
  id TEXT PRIMARY KEY, group_id TEXT NOT NULL, session_id TEXT NOT NULL,
  path TEXT NOT NULL, action TEXT NOT NULL, detail TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS idx_file_activity ON file_activity(group_id, created_at);
CREATE TABLE IF NOT EXISTS integration_plans (
  id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES integration_groups(id) ON DELETE CASCADE,
  target_branch TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, version INTEGER NOT NULL,
  payload TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS integration_approvals (
  id TEXT PRIMARY KEY, plan_id TEXT NOT NULL, plan_version INTEGER NOT NULL,
  approved_at TEXT NOT NULL, approved_by TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT '');`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func newID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func parseTS(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// CreateGroup creates a named group. Names are unique.
func (s *Store) CreateGroup(ctx context.Context, name, workspace string) (*Group, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("group name is empty")
	}
	g := &Group{ID: newID("grp"), Name: name, Workspace: workspace, Status: StatusActive, CreatedAt: time.Now().UTC()}
	_, err := s.db.ExecContext(ctx, `INSERT INTO integration_groups(id,name,workspace,status,created_at) VALUES(?,?,?,?,?)`,
		g.ID, g.Name, g.Workspace, g.Status, ts(g.CreatedAt))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("group %q already exists", name)
		}
		return nil, err
	}
	return g, nil
}

// Group resolves a group by ID or name.
func (s *Store) Group(ctx context.Context, idOrName string) (*Group, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,name,workspace,status,created_at FROM integration_groups WHERE id=? OR name=? LIMIT 1`, idOrName, idOrName)
	var g Group
	var created string
	if err := row.Scan(&g.ID, &g.Name, &g.Workspace, &g.Status, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("integration group %q not found", idOrName)
		}
		return nil, err
	}
	g.CreatedAt = parseTS(created)
	return &g, nil
}

// Groups lists all groups.
func (s *Store) Groups(ctx context.Context) ([]Group, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,workspace,status,created_at FROM integration_groups ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var g Group
		var created string
		if err := rows.Scan(&g.ID, &g.Name, &g.Workspace, &g.Status, &created); err != nil {
			return nil, err
		}
		g.CreatedAt = parseTS(created)
		out = append(out, g)
	}
	return out, rows.Err()
}

// SetGroupStatus changes a group's status.
func (s *Store) SetGroupStatus(ctx context.Context, idOrName, status string) error {
	switch status {
	case StatusActive, StatusPaused, StatusClosed:
	default:
		return fmt.Errorf("invalid group status %q", status)
	}
	g, err := s.Group(ctx, idOrName)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE integration_groups SET status=? WHERE id=?`, status, g.ID)
	return err
}

// Join adds or updates a member.
func (s *Store) Join(ctx context.Context, groupID, sessionID, alias, role string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session id is empty")
	}
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO integration_members(group_id,session_id,alias,role,joined_at) VALUES(?,?,?,?,?)
ON CONFLICT(group_id, session_id) DO UPDATE SET alias=excluded.alias, role=excluded.role`, g.ID, sessionID, alias, role, ts(time.Now().UTC()))
	return err
}

// Leave removes a member.
func (s *Store) Leave(ctx context.Context, groupID, sessionID string) error {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM integration_members WHERE group_id=? AND session_id=?`, g.ID, sessionID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("session %q is not a member", sessionID)
	}
	return nil
}

// Members lists a group's members.
func (s *Store) Members(ctx context.Context, groupID string) ([]Member, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT group_id,session_id,alias,role,joined_at FROM integration_members WHERE group_id=? ORDER BY joined_at`, g.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		var m Member
		var joined string
		if err := rows.Scan(&m.GroupID, &m.SessionID, &m.Alias, &m.Role, &joined); err != nil {
			return nil, err
		}
		m.JoinedAt = parseTS(joined)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) isMember(ctx context.Context, groupID, sessionID string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM integration_members WHERE group_id=? AND session_id=?`, groupID, sessionID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Send routes a message. The sender and a direct recipient must be members;
// an empty recipient is a broadcast. Content is untrusted and never grants
// permissions.
func (s *Store) Send(ctx context.Context, groupID, from, to, kind, content string) (*Message, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if g.Status == StatusClosed {
		return nil, fmt.Errorf("integration group %q is closed", g.Name)
	}
	if strings.TrimSpace(content) == "" {
		return nil, errors.New("message is empty")
	}
	ok, err := s.isMember(ctx, g.ID, from)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("sender %q is not a member of %q", from, g.Name)
	}
	if to != "" {
		ok, err = s.isMember(ctx, g.ID, to)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("recipient %q is not a member of %q", to, g.Name)
		}
	}
	if kind == "" {
		if to == "" {
			kind = "broadcast"
		} else {
			kind = "direct"
		}
	}
	m := &Message{ID: newID("msg"), GroupID: g.ID, From: from, To: to, Kind: kind, Content: content, CreatedAt: time.Now().UTC()}
	_, err = s.db.ExecContext(ctx, `INSERT INTO integration_messages(id,group_id,sender,recipient,kind,content,created_at) VALUES(?,?,?,?,?,?,?)`,
		m.ID, m.GroupID, m.From, m.To, m.Kind, m.Content, ts(m.CreatedAt))
	if err != nil {
		return nil, err
	}
	return m, nil
}

// MessagesSince returns messages addressed to a session (or broadcast) after
// a cursor, excluding the session's own messages, oldest first.
func (s *Store) MessagesSince(ctx context.Context, groupID string, since time.Time, forSession string, limit int) ([]Message, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,group_id,sender,recipient,kind,content,created_at
FROM integration_messages
WHERE group_id=? AND sender != ? AND (recipient=? OR recipient='') AND created_at > ?
ORDER BY created_at LIMIT ?`,
		g.ID, forSession, forSession, ts(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var created string
		if err := rows.Scan(&m.ID, &m.GroupID, &m.From, &m.To, &m.Kind, &m.Content, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = parseTS(created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Messages returns recent messages, oldest first.
func (s *Store) Messages(ctx context.Context, groupID string, limit int) ([]Message, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,group_id,sender,recipient,kind,content,created_at FROM integration_messages WHERE group_id=? ORDER BY created_at DESC LIMIT ?`, g.ID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var created string
		if err := rows.Scan(&m.ID, &m.GroupID, &m.From, &m.To, &m.Kind, &m.Content, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = parseTS(created)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, rows.Err()
}

// AddTask creates a task, validating dependencies and status.
func (s *Store) AddTask(ctx context.Context, groupID, title, description, assignee string, dependsOn []string, priority int) (*Task, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(title) == "" {
		return nil, errors.New("task title is empty")
	}
	for _, dep := range dependsOn {
		var one int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM integration_tasks WHERE id=? AND group_id=?`, dep, g.ID).Scan(&one); err != nil {
			return nil, fmt.Errorf("task dependency %q not found in group", dep)
		}
	}
	deps, _ := json.Marshal(dependsOn)
	now := time.Now().UTC()
	task := &Task{ID: newID("tsk"), GroupID: g.ID, Title: title, Description: description, Assignee: assignee, Status: "Pending", DependsOn: dependsOn, Priority: priority, CreatedAt: now, UpdatedAt: now}
	_, err = s.db.ExecContext(ctx, `INSERT INTO integration_tasks(id,group_id,title,description,assignee,status,depends_on,priority,report,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		task.ID, task.GroupID, task.Title, task.Description, task.Assignee, task.Status, string(deps), task.Priority, "", ts(now), ts(now))
	if err != nil {
		return nil, err
	}
	return task, nil
}

// Tasks lists a group's tasks.
func (s *Store) Tasks(ctx context.Context, groupID string) ([]Task, error) {
	g, err := s.Group(ctx, groupID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,group_id,title,description,assignee,status,depends_on,priority,report,created_at,updated_at FROM integration_tasks WHERE group_id=? ORDER BY priority DESC, created_at`, g.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var task Task
		var deps, created, updated string
		if err := rows.Scan(&task.ID, &task.GroupID, &task.Title, &task.Description, &task.Assignee, &task.Status, &deps, &task.Priority, &task.Report, &created, &updated); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(deps), &task.DependsOn)
		task.CreatedAt, task.UpdatedAt = parseTS(created), parseTS(updated)
		out = append(out, task)
	}
	return out, rows.Err()
}

// SetTaskStatus updates a task and its completion report.
func (s *Store) SetTaskStatus(ctx context.Context, taskID, status, report string) error {
	valid := false
	for _, x := range TaskStatuses {
		if x == status {
			valid = true
		}
	}
	if !valid {
		return fmt.Errorf("invalid task status %q", status)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE integration_tasks SET status=?, report=?, updated_at=? WHERE id=?`, status, report, ts(time.Now().UTC()), taskID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("task %q not found", taskID)
	}
	return nil
}

// NextTask returns the highest-priority Pending task whose dependencies are all
// Completed, or nil when nothing is ready.
func (s *Store) NextTask(ctx context.Context, groupID string) (*Task, error) {
	tasks, err := s.Tasks(ctx, groupID)
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	for _, task := range tasks {
		status[task.ID] = task.Status
	}
	ready := func(task Task) bool {
		for _, dep := range task.DependsOn {
			if status[dep] != "Completed" {
				return false
			}
		}
		return true
	}
	// Tasks are already sorted by priority desc, created asc.
	for i := range tasks {
		if tasks[i].Status == "Pending" && ready(tasks[i]) {
			return &tasks[i], nil
		}
	}
	return nil, nil
}
