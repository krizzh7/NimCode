package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadListGet(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "review.md", "# Review\n\ndescription: Check diffs carefully\n\nLook for injection.")
	write(t, dir, "deploy.md", "# Deploy\n\nRun the release checklist.")
	set, errs := Load([]string{dir, filepath.Join(dir, "missing")})
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if set.Count() != 2 {
		t.Fatalf("count: %d", set.Count())
	}
	names := set.Names()
	if len(names) != 2 || names[0] != "deploy" || names[1] != "review" {
		t.Fatalf("names: %v", names)
	}
	sk, ok := set.Get("REVIEW")
	if !ok || sk.Description != "Check diffs carefully" {
		t.Fatalf("skill: %+v", sk)
	}
	prompt, ok := set.Prompt("review")
	if !ok || !strings.Contains(prompt, "Look for injection") || !strings.Contains(prompt, "[skill: review]") {
		t.Fatalf("prompt: %q", prompt)
	}
	if _, ok := set.Prompt("nope"); ok {
		t.Fatal("unknown skill activated")
	}
}

func TestDuplicateResolutionAndLimits(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	write(t, a, "same.md", "from a")
	write(t, b, "same.md", "from b")
	set, _ := Load([]string{a, b})
	sk, _ := set.Get("same")
	want := filepath.Join(a, "same.md")
	if sk.Path != want {
		t.Fatalf("duplicate resolution: %s", sk.Path)
	}
	big := filepath.Join(a, "big.md")
	os.WriteFile(big, []byte(strings.Repeat("x", 70<<10)), 0o644)
	set, _ = Load([]string{a})
	if set.Count() != 1 {
		t.Fatalf("oversized skill was loaded: %d", set.Count())
	}
}

func TestNilSet(t *testing.T) {
	var s *Set
	if s.Count() != 0 || s.Names() != nil {
		t.Fatal("nil set should be empty")
	}
	if _, ok := s.Get("x"); ok {
		t.Fatal("nil set returned a skill")
	}
}
