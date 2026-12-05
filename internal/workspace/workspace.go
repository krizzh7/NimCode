// Package workspace enforces that every filesystem operation stays inside a
// single configured workspace directory.
//
// Containment is decided on canonical paths: the workspace root and the
// target are both resolved with filepath.EvalSymlinks before comparison, and
// the comparison is path-aware (filepath.Rel), never a string prefix. For a
// destination that does not exist yet, the longest existing ancestor is
// resolved and the remaining components are re-joined, so a symlinked parent
// cannot be used to escape.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ErrOutside reports a path that resolves outside the workspace.
var ErrOutside = errors.New("path is outside the workspace")

// ErrSensitive reports a path that is a known credential location.
var ErrSensitive = errors.New("path is a protected credential location")

// Workspace is a confined directory tree.
type Workspace struct {
	// Root is the canonical absolute workspace directory.
	Root string
	// AllowCrossDevice permits targets on a different filesystem device than
	// the root (for example a bind mount inside the workspace).
	AllowCrossDevice bool
}

// Open canonicalizes path and requires it to be an existing directory.
func Open(path string, allowCrossDevice bool) (*Workspace, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("workspace path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("workspace %s: %w", path, err)
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("workspace %s: %w", path, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace %s is not a directory", real)
	}
	return &Workspace{Root: filepath.Clean(real), AllowCrossDevice: allowCrossDevice}, nil
}

// Contains reports whether the canonical path p is inside the workspace.
func (w *Workspace) Contains(p string) bool {
	if w == nil || w.Root == "" || p == "" {
		return false
	}
	rel, err := filepath.Rel(w.Root, filepath.Clean(p))
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// Rel returns the workspace-relative slash path for a canonical path.
func (w *Workspace) Rel(p string) (string, error) {
	rel, err := filepath.Rel(w.Root, p)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrOutside
	}
	return filepath.ToSlash(rel), nil
}

// Resolve canonicalizes p (relative paths are joined to the root) and checks
// containment. It works for existing and non-existing targets.
//
// The returned path is inside the workspace but may point at a file that does
// not exist yet. Callers that write should create parent directories with
// MkdirAll and prefer O_NOFOLLOW / atomic rename where practical.
func (w *Workspace) Resolve(p string) (string, error) {
	if w == nil || w.Root == "" {
		return "", errors.New("workspace is not configured")
	}
	if strings.TrimSpace(p) == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	var candidate string
	if filepath.IsAbs(p) {
		candidate = filepath.Clean(p)
	} else {
		candidate = filepath.Clean(filepath.Join(w.Root, p))
	}
	resolved, err := resolveExistingPrefix(candidate)
	if err != nil {
		return "", err
	}
	if !w.Contains(resolved) {
		return "", fmt.Errorf("%w: %s", ErrOutside, p)
	}
	if isSensitive(resolved) {
		return "", fmt.Errorf("%w: %s", ErrSensitive, p)
	}
	if !w.AllowCrossDevice {
		if err := w.sameDevice(resolved); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

// resolveExistingPrefix resolves symlinks in the longest existing prefix of p
// and appends the non-existing remainder unchanged.
func resolveExistingPrefix(p string) (string, error) {
	cur := filepath.Clean(p)
	var rest []string
	for {
		info, err := os.Lstat(cur)
		if err == nil {
			_ = info
			base, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", fmt.Errorf("resolve %s: %w", cur, err)
			}
			for i := len(rest) - 1; i >= 0; i-- {
				base = filepath.Join(base, rest[i])
			}
			return filepath.Clean(base), nil
		}
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("stat %s: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", fmt.Errorf("cannot resolve %s", p)
		}
		rest = append(rest, filepath.Base(cur))
		cur = parent
	}
}

// sameDevice rejects a target that lives on a different filesystem device
// than the workspace root. This catches unexpected mount boundaries.
func (w *Workspace) sameDevice(p string) error {
	rootDev, ok := deviceOf(w.Root)
	if !ok {
		return nil
	}
	target := p
	for {
		if dev, ok := deviceOf(target); ok {
			if dev != rootDev {
				return fmt.Errorf("%w: %s is on a different filesystem device", ErrOutside, p)
			}
			return nil
		}
		parent := filepath.Dir(target)
		if parent == target {
			return nil
		}
		target = parent
	}
}

func deviceOf(p string) (uint64, bool) {
	info, err := os.Stat(p)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true
}

// isSensitive blocks well-known credential locations even when a workspace
// happens to contain them (for example when the workspace is the home dir).
func isSensitive(p string) bool {
	home, err := os.UserHomeDir()
	clean := filepath.Clean(p)
	if err == nil && home != "" {
		blocked := []string{
			filepath.Join(home, ".ssh"),
			filepath.Join(home, ".aws"),
			filepath.Join(home, ".gnupg"),
			filepath.Join(home, ".kube", "config"),
			filepath.Join(home, ".config", "gcloud"),
			filepath.Join(home, ".docker", "config.json"),
			filepath.Join(home, ".netrc"),
		}
		for _, b := range blocked {
			if clean == b || strings.HasPrefix(clean, b+string(filepath.Separator)) {
				return true
			}
		}
	}
	switch clean {
	case "/etc/shadow", "/etc/gshadow", "/root/.ssh":
		return true
	}
	return false
}
