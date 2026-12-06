package merge

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
}

func TestCleanMerge(t *testing.T) {
	requireGit(t)
	base := "a\nb\nc\nd\ne\n"
	ours := "a\nB\nc\nd\ne\n"
	theirs := "a\nb\nc\nD\ne\n"
	res, err := Files(context.Background(), []byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Clean || res.Conflicts != 0 {
		t.Fatalf("not clean: %+v", res)
	}
	if got := string(res.Merged); got != "a\nB\nc\nD\ne\n" {
		t.Fatalf("merged: %q", got)
	}
}

func TestConflict(t *testing.T) {
	requireGit(t)
	base := "a\nb\nc\n"
	ours := "a\nOURS\nc\n"
	theirs := "a\nTHEIRS\nc\n"
	res, err := Files(context.Background(), []byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatal(err)
	}
	if res.Clean || res.Conflicts != 1 {
		t.Fatalf("conflict not reported: %+v", res)
	}
	text := string(res.Merged)
	for _, marker := range []string{"<<<<<<<", "=======", ">>>>>>>"} {
		if !strings.Contains(text, marker) {
			t.Fatalf("missing %q in:\n%s", marker, text)
		}
	}
	if !strings.Contains(text, "OURS") || !strings.Contains(text, "THEIRS") {
		t.Fatal("both sides must be preserved in a conflict")
	}
}

func TestNonOverlappingInsertions(t *testing.T) {
	requireGit(t)
	base := "one\ntwo\nthree\n"
	ours := "one\nours-insert\ntwo\nthree\n"
	theirs := "one\ntwo\nthree\ntheirs-insert\n"
	res, err := Files(context.Background(), []byte(base), []byte(ours), []byte(theirs))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Clean {
		t.Fatalf("independent insertions conflicted: %+v", res)
	}
	got := string(res.Merged)
	if !strings.Contains(got, "ours-insert") || !strings.Contains(got, "theirs-insert") {
		t.Fatalf("merged: %q", got)
	}
}

func TestCancellation(t *testing.T) {
	requireGit(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Files(ctx, []byte("a\n"), []byte("b\n"), []byte("c\n")); err == nil {
		t.Fatal("expected cancellation error")
	}
}
