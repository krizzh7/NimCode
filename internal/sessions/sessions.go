// Package sessions persists conversations in SQLite.
//
// Stored content is passed through credential redaction before it is written.
// API keys are never part of a session record.
package sessions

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
	"strconv"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/redact"
	_ "modernc.org/sqlite"
)

// Session is one persisted conversation.
type Session struct {
	ID           string
	Alias        string
	Role         string
	Workspace    string
	Provider     string
	Model        string
	Title        string
	Status       string
	InputTokens  int
	OutputTokens int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Store is the SQLite session database.
type Store struct {
	db     *sql.DB
	path   string
	cipher *contentCipher
}

// Open creates or opens the database at path.
func Open(path string) (*Store, error) {
	return open(path, nil)
}

// OpenEncrypted opens the database and encrypts message content at rest with
// a key stored at keyPath. Existing plaintext rows remain readable.
func OpenEncrypted(path, keyPath string) (*Store, error) {
	key, err := loadOrCreateKey(keyPath)
	if err != nil {
		return nil, err
	}
	cc, err := newContentCipher(key)
	if err != nil {
		return nil, err
	}
	return open(path, cc)
}

func open(path string, cc *contentCipher) (*Store, error) {
	if path == "" || path == ":memory:" {
		path = ":memory:"
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	s := &Store{db: db, path: path, cipher: cc}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
	} {
		if _, err := db.ExecContext(ctx, pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS sessions (
  id            TEXT PRIMARY KEY,
  alias         TEXT NOT NULL DEFAULT '',
  role          TEXT NOT NULL DEFAULT '',
  workspace     TEXT NOT NULL,
  provider      TEXT NOT NULL,
  model         TEXT NOT NULL,
  title         TEXT NOT NULL DEFAULT '',
  status        TEXT NOT NULL DEFAULT 'active',
  input_tokens  INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS messages (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  seq          INTEGER NOT NULL,
  role         TEXT NOT NULL,
  content      TEXT NOT NULL,
  name         TEXT NOT NULL DEFAULT '',
  tool_call_id TEXT NOT NULL DEFAULT '',
  tool_calls   TEXT NOT NULL DEFAULT '',
  created_at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_session ON messages(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`)
	if err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "sessions", "alias", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.ensureColumn(ctx, "sessions", "role", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	if err := s.backfillAliases(ctx); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_alias ON sessions(alias) WHERE alias != ''`)
	return err
}

// ensureColumn adds a column when an older database lacks it.
func (s *Store) ensureColumn(ctx context.Context, table, column, ddl string) error {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err = s.db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column+" "+ddl)
	return err
}

// backfillAliases gives every legacy session a unique alias.
func (s *Store) backfillAliases(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id, alias FROM sessions ORDER BY created_at`)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	var missing []string
	for rows.Next() {
		var id, alias string
		if err := rows.Scan(&id, &alias); err != nil {
			rows.Close()
			return err
		}
		if alias == "" {
			missing = append(missing, id)
		} else {
			used[alias] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range missing {
		alias := freeAlias(used)
		used[alias] = true
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET alias=? WHERE id=?`, alias, id); err != nil {
			return err
		}
	}
	return nil
}

// freeAlias returns the first unused session-N alias.
func freeAlias(used map[string]bool) string {
	for n := 1; ; n++ {
		alias := fmt.Sprintf("session-%d", n)
		if !used[alias] {
			return alias
		}
	}
}

// nextAlias returns a monotonically increasing alias. The sequence is
// persisted, so a deleted session's alias is never reused.
func (s *Store) nextAlias(ctx context.Context) (string, error) {
	seq := 0
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='alias_seq'`).Scan(&raw)
	switch {
	case err == nil:
		seq, _ = strconv.Atoi(raw)
	case errors.Is(err, sql.ErrNoRows):
		rows, qerr := s.db.QueryContext(ctx, `SELECT alias FROM sessions WHERE alias != ''`)
		if qerr != nil {
			return "", qerr
		}
		for rows.Next() {
			var alias string
			if serr := rows.Scan(&alias); serr != nil {
				rows.Close()
				return "", serr
			}
			if n, aerr := strconv.Atoi(strings.TrimPrefix(alias, "session-")); strings.HasPrefix(alias, "session-") && aerr == nil && n > seq {
				seq = n
			}
		}
		rows.Close()
		if rerr := rows.Err(); rerr != nil {
			return "", rerr
		}
	default:
		return "", err
	}
	seq++
	if _, err := s.db.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES('alias_seq',?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, strconv.Itoa(seq)); err != nil {
		return "", err
	}
	return fmt.Sprintf("session-%d", seq), nil
}

// Rename changes a session alias without changing its internal ID.
func (s *Store) Rename(ctx context.Context, idOrAlias, newAlias string) error {
	newAlias = strings.TrimSpace(newAlias)
	if newAlias == "" || strings.ContainsAny(newAlias, " \t\n") {
		return fmt.Errorf("invalid alias %q", newAlias)
	}
	sess, err := s.find(ctx, idOrAlias)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE sessions SET alias=?, updated_at=? WHERE id=?`, newAlias, ts(time.Now().UTC()), sess.ID)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return fmt.Errorf("alias %q is already in use", newAlias)
	}
	return err
}

// SetRole records a session's role label.
func (s *Store) SetRole(ctx context.Context, idOrAlias, role string) error {
	sess, err := s.find(ctx, idOrAlias)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE sessions SET role=?, updated_at=? WHERE id=?`, strings.TrimSpace(role), ts(time.Now().UTC()), sess.ID)
	return err
}

// SetStatus records a session's status.
func (s *Store) SetStatus(ctx context.Context, idOrAlias, status string) error {
	sess, err := s.find(ctx, idOrAlias)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE sessions SET status=?, updated_at=? WHERE id=?`, status, ts(time.Now().UTC()), sess.ID)
	return err
}

// Find resolves a session by internal ID or alias.
func (s *Store) Find(ctx context.Context, idOrAlias string) (*Session, error) {
	return s.find(ctx, idOrAlias)
}

func (s *Store) find(ctx context.Context, idOrAlias string) (*Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, alias, role, workspace, provider, model, title, status, input_tokens, output_tokens, created_at, updated_at FROM sessions WHERE id=? OR alias=? LIMIT 1`, idOrAlias, idOrAlias)
	return scanSession(row)
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the database path.
func (s *Store) Path() string { return s.path }

func newID(prefix string) string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// Create inserts a session and returns it with an ID and timestamps.
func (s *Store) Create(ctx context.Context, sess Session) (*Session, error) {
	if sess.ID == "" {
		sess.ID = newID("ses")
	}
	now := time.Now().UTC()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	sess.UpdatedAt = now
	if sess.Status == "" {
		sess.Status = "active"
	}
	if sess.Alias == "" {
		alias, err := s.nextAlias(ctx)
		if err != nil {
			return nil, err
		}
		sess.Alias = alias
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions
(id, alias, role, workspace, provider, model, title, status, input_tokens, output_tokens, created_at, updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		sess.ID, sess.Alias, sess.Role, sess.Workspace, sess.Provider, sess.Model, sess.Title, sess.Status,
		sess.InputTokens, sess.OutputTokens, ts(sess.CreatedAt), ts(sess.UpdatedAt))
	if err != nil {
		return nil, err
	}
	return &sess, nil
}

// Update writes mutable session fields.
func (s *Store) Update(ctx context.Context, sess *Session) error {
	sess.UpdatedAt = time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET model=?, title=?, status=?, input_tokens=?, output_tokens=?, updated_at=? WHERE id=?`,
		sess.Model, sess.Title, sess.Status, sess.InputTokens, sess.OutputTokens, ts(sess.UpdatedAt), sess.ID)
	return err
}

// AddUsage increments token counters.
func (s *Store) AddUsage(ctx context.Context, id string, input, output int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET input_tokens=input_tokens+?, output_tokens=output_tokens+?, updated_at=? WHERE id=?`,
		input, output, ts(time.Now().UTC()), id)
	return err
}

// AppendMessage persists one conversation message.
func (s *Store) AppendMessage(ctx context.Context, sessionID string, m conv.Message) error {
	var seq int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0)+1 FROM messages WHERE session_id=?`, sessionID).Scan(&seq); err != nil {
		return err
	}
	if m.ID == "" {
		m.ID = newID("msg")
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	calls, err := json.Marshal(m.ToolCalls)
	if err != nil {
		return err
	}
	toolCalls := ""
	if len(m.ToolCalls) > 0 {
		toolCalls = string(calls)
	}
	content := redact.String(m.Content, nil)
	if s.cipher != nil {
		content, err = s.cipher.encrypt(content)
		if err != nil {
			return err
		}
		if toolCalls != "" {
			toolCalls, err = s.cipher.encrypt(toolCalls)
			if err != nil {
				return err
			}
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO messages
(id, session_id, seq, role, content, name, tool_call_id, tool_calls, created_at)
VALUES (?,?,?,?,?,?,?,?,?)`,
		m.ID, sessionID, seq, m.Role, content, m.Name, m.ToolCallID, toolCalls, ts(m.CreatedAt))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE sessions SET updated_at=? WHERE id=?`, ts(time.Now().UTC()), sessionID)
	return err
}

// AppendMessages persists several messages in order.
func (s *Store) AppendMessages(ctx context.Context, sessionID string, msgs []conv.Message) error {
	for _, m := range msgs {
		if err := s.AppendMessage(ctx, sessionID, m); err != nil {
			return err
		}
	}
	return nil
}

// Messages loads a session's conversation in order.
func (s *Store) Messages(ctx context.Context, sessionID string) ([]conv.Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, role, content, name, tool_call_id, tool_calls, created_at
FROM messages WHERE session_id=? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []conv.Message
	for rows.Next() {
		var m conv.Message
		var toolCalls, created string
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &m.Name, &m.ToolCallID, &toolCalls, &created); err != nil {
			return nil, err
		}
		if s.cipher != nil {
			if m.Content, err = s.cipher.decrypt(m.Content); err != nil {
				return nil, fmt.Errorf("decrypt message %s: %w", m.ID, err)
			}
			if toolCalls != "" {
				if toolCalls, err = s.cipher.decrypt(toolCalls); err != nil {
					return nil, fmt.Errorf("decrypt tool calls for %s: %w", m.ID, err)
				}
			}
		}
		if toolCalls != "" {
			if err := json.Unmarshal([]byte(toolCalls), &m.ToolCalls); err != nil {
				return nil, err
			}
		}
		m.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Get loads session metadata.
func (s *Store) Get(ctx context.Context, id string) (*Session, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, alias, role, workspace, provider, model, title, status, input_tokens, output_tokens, created_at, updated_at FROM sessions WHERE id=?`, id)
	return scanSession(row)
}

// Resume loads metadata and messages.
func (s *Store) Resume(ctx context.Context, id string) (*Session, []conv.Message, error) {
	sess, err := s.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	msgs, err := s.Messages(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return sess, msgs, nil
}

// List returns recent sessions, newest first.
func (s *Store) List(ctx context.Context, limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, alias, role, workspace, provider, model, title, status, input_tokens, output_tokens, created_at, updated_at
FROM sessions ORDER BY updated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sess)
	}
	return out, rows.Err()
}

// Search finds sessions whose title, workspace, model, or message content
// contains query.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 20
	}
	like := "%" + query + "%"
	rows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT s.id, s.alias, s.role, s.workspace, s.provider, s.model, s.title, s.status, s.input_tokens, s.output_tokens, s.created_at, s.updated_at
FROM sessions s LEFT JOIN messages m ON m.session_id = s.id
WHERE s.title LIKE ? OR s.workspace LIKE ? OR s.model LIKE ? OR m.content LIKE ?
ORDER BY s.updated_at DESC LIMIT ?`, like, like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sess)
	}
	return out, rows.Err()
}

// Delete removes a session and its messages.
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("session %s not found", id)
	}
	return nil
}

// ExportMarkdown renders a session as Markdown.
func (s *Store) ExportMarkdown(ctx context.Context, id string) (string, error) {
	sess, msgs, err := s.Resume(ctx, id)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# NimCode session %s\n\n", sess.ID)
	fmt.Fprintf(&b, "- Workspace: `%s`\n- Provider: %s\n- Model: %s\n- Created: %s\n- Tokens: %d in / %d out\n\n",
		sess.Workspace, sess.Provider, sess.Model, sess.CreatedAt.Format(time.RFC3339), sess.InputTokens, sess.OutputTokens)
	for _, m := range msgs {
		switch m.Role {
		case conv.RoleUser:
			b.WriteString("## User\n\n")
		case conv.RoleAssistant:
			b.WriteString("## Assistant\n\n")
		case conv.RoleTool:
			fmt.Fprintf(&b, "### Tool result: %s\n\n", m.Name)
		default:
			fmt.Fprintf(&b, "## %s\n\n", m.Role)
		}
		b.WriteString(m.Content)
		b.WriteString("\n\n")
	}
	return b.String(), nil
}

// ExportJSON renders a session and its messages as JSON.
func (s *Store) ExportJSON(ctx context.Context, id string) ([]byte, error) {
	sess, msgs, err := s.Resume(ctx, id)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"session":  sess,
		"messages": msgs,
	}
	return json.MarshalIndent(payload, "", "  ")
}

type scanner interface {
	Scan(dest ...any) error
}

func scanSession(row scanner) (*Session, error) {
	var sess Session
	var created, updated string
	if err := row.Scan(&sess.ID, &sess.Alias, &sess.Role, &sess.Workspace, &sess.Provider, &sess.Model, &sess.Title,
		&sess.Status, &sess.InputTokens, &sess.OutputTokens, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errors.New("session not found")
		}
		return nil, err
	}
	sess.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	sess.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return &sess, nil
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
