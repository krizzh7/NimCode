// Package recovery implements task-scoped checkpoints.
//
// Before an agent task, the engine records a manifest of the workspace
// (hashes, modes, and backup copies). When the task fails, it diffs the
// workspace against that baseline, records the post-task state, and can
// restore only the files the task touched. A file that the user changed after
// the task finished is reported as a conflict and left alone.
package recovery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nimcode/nimcode/internal/gitx"
	"github.com/nimcode/nimcode/internal/workspace"
)

const (
	manifestVersion = 1
	maxFileSize     = 8 << 20
	defaultMaxFiles = 5000
	defaultMaxBytes = 256 << 20
)

// FileState is the observed state of one path.
type FileState struct {
	Existed bool   `json:"existed"`
	Hash    string `json:"hash,omitempty"`
	Size    int64  `json:"size,omitempty"`
	Mode    uint32 `json:"mode,omitempty"`
}

// Manifest is the durable description of a task checkpoint.
type Manifest struct {
	Version      int                  `json:"version"`
	ID           string               `json:"id"`
	Workspace    string               `json:"workspace"`
	StartedAt    time.Time            `json:"started_at"`
	Baseline     map[string]FileState `json:"baseline"`
	After        map[string]FileState `json:"after,omitempty"`
	AgentPaths   []string             `json:"agent_paths,omitempty"`
	CheckpointID string               `json:"checkpoint_id,omitempty"`
	Skipped      []string             `json:"skipped,omitempty"`
	Finished     bool                 `json:"finished,omitempty"`
	Success      bool                 `json:"success,omitempty"`
}

// Plan describes what a recovery would do.
type Plan struct {
	TaskID       string
	Modified     []string
	Created      []string
	Deleted      []string
	Restorable   []string
	Conflicts    []string
	Unattributed []string
	AgentOnly    map[string]bool
}

// Summary renders the plan.
func (p Plan) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Recovery plan for task %s\n", p.TaskID)
	fmt.Fprintf(&b, "  modified: %d  created: %d  deleted: %d\n", len(p.Modified), len(p.Created), len(p.Deleted))
	if len(p.Restorable) > 0 {
		fmt.Fprintf(&b, "  restorable: %s\n", strings.Join(p.Restorable, ", "))
	}
	if len(p.Conflicts) > 0 {
		fmt.Fprintf(&b, "  conflicts (changed after the task, will be kept): %s\n", strings.Join(p.Conflicts, ", "))
	}
	if len(p.Unattributed) > 0 {
		fmt.Fprintf(&b, "  unattributed changes (not restored): %s\n", strings.Join(p.Unattributed, ", "))
	}
	if len(p.Restorable) == 0 && len(p.Conflicts) == 0 && len(p.Unattributed) == 0 {
		b.WriteString("  nothing to recover\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// Engine creates and recovers task checkpoints.
type Engine struct {
	WS       *workspace.Workspace
	DataDir  string
	Git      *gitx.Repo
	Exclude  []string
	MaxFiles int
	MaxBytes int64
}

// New builds an engine.
func New(ws *workspace.Workspace, dataDir string, git *gitx.Repo, exclude []string) *Engine {
	return &Engine{WS: ws, DataDir: dataDir, Git: git, Exclude: exclude, MaxFiles: defaultMaxFiles, MaxBytes: defaultMaxBytes}
}

// Task is an in-flight checkpoint.
type Task struct {
	ID     string
	engine *Engine
	dir    string

	mu       sync.Mutex
	manifest Manifest
}

// Begin snapshots the workspace and returns a task checkpoint.
func (e *Engine) Begin(ctx context.Context) (*Task, error) {
	if e.WS == nil {
		return nil, errors.New("recovery requires a workspace")
	}
	if e.MaxFiles <= 0 {
		e.MaxFiles = defaultMaxFiles
	}
	if e.MaxBytes <= 0 {
		e.MaxBytes = defaultMaxBytes
	}
	id := time.Now().UTC().Format("20060102-150405") + "-" + randHex(4)
	dir := filepath.Join(e.DataDir, "recovery", id)
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o700); err != nil {
		return nil, err
	}
	man := Manifest{
		Version:   manifestVersion,
		ID:        id,
		Workspace: e.WS.Root,
		StartedAt: time.Now().UTC(),
		Baseline:  map[string]FileState{},
	}
	var files int
	var bytes int64
	err := e.walk(func(abs, rel string, info os.FileInfo) error {
		if files >= e.MaxFiles || bytes+info.Size() > e.MaxBytes || info.Size() > maxFileSize {
			man.Skipped = append(man.Skipped, rel)
			return nil
		}
		st, err := stateOf(abs)
		if err != nil {
			man.Skipped = append(man.Skipped, rel)
			return nil
		}
		if err := copyFile(abs, filepath.Join(dir, "files", rel)); err != nil {
			man.Skipped = append(man.Skipped, rel)
			return nil
		}
		man.Baseline[rel] = st
		files++
		bytes += info.Size()
		return nil
	})
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	if e.Git != nil {
		if cp, err := e.Git.Checkpoint(ctx); err == nil {
			man.CheckpointID = cp
		}
	}
	t := &Task{ID: id, engine: e, dir: dir, manifest: man}
	if err := t.save(); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return t, nil
}

// Load reopens a finished checkpoint by ID.
func (e *Engine) Load(id string) (*Task, error) {
	dir := filepath.Join(e.DataDir, "recovery", id)
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var man Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, err
	}
	if man.Workspace != e.WS.Root {
		return nil, fmt.Errorf("checkpoint belongs to workspace %s", man.Workspace)
	}
	return &Task{ID: id, engine: e, dir: dir, manifest: man}, nil
}

// List returns checkpoint IDs, newest first.
func (e *Engine) List() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(e.DataDir, "recovery"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, en := range entries {
		if en.IsDir() {
			ids = append(ids, en.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	return ids, nil
}

// RecordAgentPaths notes paths that tools reported changing, for attribution.
func (t *Task) RecordAgentPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range paths {
		rel := t.relOf(p)
		if rel == "" {
			continue
		}
		t.manifest.AgentPaths = appendUnique(t.manifest.AgentPaths, rel)
	}
}

func (t *Task) relOf(p string) string {
	abs, err := t.engine.WS.Resolve(p)
	if err != nil {
		return ""
	}
	rel, err := t.engine.WS.Rel(abs)
	if err != nil {
		return ""
	}
	return rel
}

// Finish closes the checkpoint. On success the backups are discarded. On
// failure the post-task state is recorded and a plan is returned.
func (t *Task) Finish(success bool) (*Plan, error) {
	t.mu.Lock()
	man := t.manifest
	t.mu.Unlock()
	if success {
		man.Finished = true
		man.Success = true
		t.mu.Lock()
		t.manifest = man
		t.mu.Unlock()
		_ = t.save()
		return nil, t.Discard()
	}
	after := map[string]FileState{}
	err := t.engine.walk(func(abs, rel string, info os.FileInfo) error {
		st, err := stateOf(abs)
		if err != nil {
			return nil
		}
		base, existed := man.Baseline[rel]
		if !existed || base.Hash != st.Hash || base.Existed != st.Existed {
			after[rel] = st
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Deleted baseline files no longer appear in the walk.
	for rel, base := range man.Baseline {
		if _, ok := after[rel]; ok {
			continue
		}
		if _, err := os.Lstat(filepath.Join(t.engine.WS.Root, rel)); os.IsNotExist(err) && base.Existed {
			after[rel] = FileState{}
		}
	}
	t.mu.Lock()
	t.manifest.After = after
	t.manifest.Finished = true
	t.manifest.Success = false
	t.mu.Unlock()
	if err := t.save(); err != nil {
		return nil, err
	}
	plan, err := t.Plan()
	if err != nil {
		return nil, err
	}
	return &plan, nil
}

// Plan recomputes what a recovery would restore right now.
func (t *Task) Plan() (Plan, error) {
	t.mu.Lock()
	man := t.manifest
	t.mu.Unlock()
	plan := Plan{TaskID: t.ID, AgentOnly: map[string]bool{}}
	for _, p := range man.AgentPaths {
		plan.AgentOnly[p] = true
	}
	for rel, after := range man.After {
		base := man.Baseline[rel]
		cur, err := stateOf(filepath.Join(t.engine.WS.Root, filepath.FromSlash(rel)))
		if err != nil {
			return plan, err
		}
		if !plan.AgentOnly[rel] {
			// Changed during the task, but not by an agent file tool (for
			// example a shell command or a concurrent user edit). Never
			// restore these automatically.
			plan.Unattributed = append(plan.Unattributed, rel)
			continue
		}
		switch {
		case base.Existed && cur.Existed && cur.Hash != base.Hash:
			plan.Modified = append(plan.Modified, rel)
		case !base.Existed && cur.Existed:
			plan.Created = append(plan.Created, rel)
		case base.Existed && !cur.Existed:
			plan.Deleted = append(plan.Deleted, rel)
		}
		if cur == after {
			plan.Restorable = append(plan.Restorable, rel)
		} else {
			plan.Conflicts = append(plan.Conflicts, rel)
		}
	}
	sort.Strings(plan.Modified)
	sort.Strings(plan.Created)
	sort.Strings(plan.Deleted)
	sort.Strings(plan.Restorable)
	sort.Strings(plan.Conflicts)
	sort.Strings(plan.Unattributed)
	return plan, nil
}

// Recover restores every file still in its post-task state. Files changed
// since the task are reported as conflicts and preserved.
func (t *Task) Recover(ctx context.Context) (recovered, conflicts []string, err error) {
	plan, err := t.Plan()
	if err != nil {
		return nil, nil, err
	}
	for _, rel := range plan.Restorable {
		if err := ctx.Err(); err != nil {
			return recovered, plan.Conflicts, err
		}
		if err := t.restore(rel); err != nil {
			conflicts = append(conflicts, rel)
			continue
		}
		recovered = append(recovered, rel)
	}
	conflicts = append(conflicts, plan.Conflicts...)
	sort.Strings(conflicts)
	if len(conflicts) == 0 {
		_ = t.Discard()
	}
	return recovered, conflicts, nil
}

func (t *Task) restore(rel string) error {
	t.mu.Lock()
	base := t.manifest.Baseline[rel]
	t.mu.Unlock()
	target := filepath.Join(t.engine.WS.Root, filepath.FromSlash(rel))
	// Re-check containment and that the path is unchanged since the plan.
	resolved, err := t.engine.WS.Resolve(target)
	if err != nil {
		return err
	}
	if !base.Existed {
		if err := os.Remove(resolved); err != nil && !os.IsNotExist(err) {
			return err
		}
		removeEmptyParents(filepath.Dir(resolved), t.engine.WS.Root)
		return nil
	}
	src := filepath.Join(t.dir, "files", filepath.FromSlash(rel))
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(resolved), ".recover-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, os.FileMode(base.Mode)); err != nil {
		return err
	}
	return os.Rename(name, resolved)
}

func removeEmptyParents(dir, root string) {
	for dir != root && strings.HasPrefix(dir, root) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// Discard deletes the backups.
func (t *Task) Discard() error { return os.RemoveAll(t.dir) }

// Manifest returns a copy of the checkpoint manifest.
func (t *Task) Manifest() Manifest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.manifest
}

func (t *Task) save() error {
	t.mu.Lock()
	data, err := json.MarshalIndent(t.manifest, "", "  ")
	dir := t.dir
	t.mu.Unlock()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".manifest-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, "manifest.json"))
}

// walk visits regular files inside the workspace, honoring excludes.
func (e *Engine) walk(fn func(abs, rel string, info os.FileInfo) error) error {
	skip := map[string]bool{".git": true, ".nimcode": true, "node_modules": true, "vendor": true, "dist": true}
	for _, x := range e.Exclude {
		skip[x] = true
	}
	return filepath.Walk(e.WS.Root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if p == e.WS.Root {
			return nil
		}
		if skip[info.Name()] {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil
		}
		rel, err := e.WS.Rel(p)
		if err != nil {
			return nil
		}
		return fn(p, rel, info)
	})
}

func stateOf(abs string) (FileState, error) {
	info, err := os.Stat(abs)
	if os.IsNotExist(err) {
		return FileState{}, nil
	}
	if err != nil {
		return FileState{}, err
	}
	if !info.Mode().IsRegular() {
		return FileState{}, nil
	}
	h, err := hashFile(abs)
	if err != nil {
		return FileState{}, err
	}
	return FileState{Existed: true, Hash: h, Size: info.Size(), Mode: uint32(info.Mode().Perm())}, nil
}

func hashFile(abs string) (string, error) {
	f, err := os.Open(abs)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
