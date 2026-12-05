package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *Workspace {
	t.Helper()
	w, err := Open(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestRelativePathInside(t *testing.T) {
	w := open(t)
	got, err := w.Resolve("a/b/c.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(w.Root, "a", "b", "c.txt")
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestTraversalRejected(t *testing.T) {
	w := open(t)
	for _, p := range []string{"../x", "a/../../x", "../../etc/passwd", "./../"} {
		if _, err := w.Resolve(p); !errors.Is(err, ErrOutside) {
			t.Fatalf("%q should be rejected, got %v", p, err)
		}
	}
}

func TestAbsoluteEscapeRejected(t *testing.T) {
	w := open(t)
	if _, err := w.Resolve("/etc/hostname"); !errors.Is(err, ErrOutside) {
		t.Fatalf("absolute escape allowed: %v", err)
	}
	inside := filepath.Join(w.Root, "ok.txt")
	if _, err := w.Resolve(inside); err != nil {
		t.Fatalf("absolute inside path rejected: %v", err)
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	w := open(t)
	outside := t.TempDir()
	link := filepath.Join(w.Root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := w.Resolve("escape/secret.txt"); !errors.Is(err, ErrOutside) {
		t.Fatalf("symlink escape allowed: %v", err)
	}
	// A symlink that points back inside is fine.
	inner := filepath.Join(w.Root, "inner")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inner, filepath.Join(w.Root, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Resolve("alias/file.txt"); err != nil {
		t.Fatalf("inside symlink rejected: %v", err)
	}
}

func TestNonexistentNestedUnderSymlinkParent(t *testing.T) {
	w := open(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(w.Root, "out")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := w.Resolve("out/deep/new/file.txt"); !errors.Is(err, ErrOutside) {
		t.Fatalf("nonexistent path under escaping symlink allowed: %v", err)
	}
}

func TestNestedDirectoryInside(t *testing.T) {
	w := open(t)
	dir := filepath.Join(w.Root, "x", "y", "z")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := w.Resolve("x/y/z/file.go")
	if err != nil {
		t.Fatal(err)
	}
	if !w.Contains(got) {
		t.Fatalf("resolved path not contained: %s", got)
	}
}

func TestPrefixSiblingNotContained(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "ws")
	sibling := filepath.Join(parent, "ws-evil")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := Open(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if w.Contains(sibling) {
		t.Fatal("prefix sibling must not be contained")
	}
	if _, err := w.Resolve(sibling); !errors.Is(err, ErrOutside) {
		t.Fatalf("prefix sibling allowed: %v", err)
	}
}

func TestSensitivePathRejected(t *testing.T) {
	w := open(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	// Only meaningful if the workspace contains the home dir; construct the
	// check directly against a canonical sensitive path instead.
	ssh := filepath.Join(home, ".ssh", "id_rsa")
	if !isSensitive(ssh) {
		t.Fatalf("%s should be sensitive", ssh)
	}
	_ = w
}

func TestNullByteRejected(t *testing.T) {
	w := open(t)
	if _, err := w.Resolve("a\x00b"); err == nil {
		t.Fatal("NUL byte accepted")
	}
}
