package context

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildRespectsGitignoreAndExcludes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "main.go", "package main\n\nfunc main() {}\n")
	write(t, root, ".gitignore", "ignored/\n*.log\n!keep.log\n")
	write(t, root, "ignored/bad.go", "package bad\n")
	write(t, root, "debug.log", "noise\n")
	write(t, root, "keep.log", "kept\n")
	write(t, root, "node_modules/lib.js", "x\n")
	write(t, root, "go.mod", "module example.com/x\n")
	write(t, root, "bin.dat", "a\x00b")
	idx, err := Build(root, []string{"node_modules"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range idx.Files {
		got[f.Rel] = true
	}
	if !got["main.go"] {
		t.Fatal("main.go missing")
	}
	if got["ignored/bad.go"] {
		t.Fatal("gitignored dir was indexed")
	}
	if got["debug.log"] {
		t.Fatal("ignored log was indexed")
	}
	if !got["keep.log"] {
		t.Fatal("negated gitignore rule was not honored")
	}
	if got["node_modules/lib.js"] {
		t.Fatal("excluded dir was indexed")
	}
	if got["bin.dat"] {
		t.Fatal("binary file was indexed")
	}
	if len(idx.BuildSystems) == 0 || idx.BuildSystems[0] != "Go modules" {
		t.Fatalf("build systems: %v", idx.BuildSystems)
	}
	if len(idx.TestFrameworks) == 0 || idx.TestFrameworks[0] != "go test" {
		t.Fatalf("test frameworks: %v", idx.TestFrameworks)
	}
}

func TestSymbolsAndMap(t *testing.T) {
	root := t.TempDir()
	write(t, root, "svc/user.go", "package svc\n\nfunc LoadUser() {}\n\ntype UserStore struct{}\n")
	write(t, root, "go.mod", "module example.com/x\n")
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	f, ok := idx.Find("svc/user.go")
	if !ok {
		t.Fatal("user.go missing")
	}
	joined := strings.Join(f.Symbols, ",")
	if !strings.Contains(joined, "LoadUser") || !strings.Contains(joined, "UserStore") {
		t.Fatalf("symbols: %v", f.Symbols)
	}
	m := idx.Map(50)
	if !strings.Contains(m, "svc/") || !strings.Contains(m, "user.go") {
		t.Fatalf("map:\n%s", m)
	}
}

func TestPackPrioritizesRelevantFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "auth/session.go", "package auth\n\nfunc RefreshSession() {}\n")
	write(t, root, "billing/invoice.go", "package billing\n\nfunc Invoice() {}\n")
	write(t, root, "README.md", "# project\n")
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(idx, 2000)
	snips, used := m.Pack("fix session refresh", nil)
	if len(snips) == 0 || used == 0 {
		t.Fatal("nothing packed")
	}
	if snips[0].Path != "auth/session.go" {
		t.Fatalf("expected session.go first, got %v", snips)
	}
}

func TestPackRespectsBudgetAndDedupes(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("func Foo() {}\n", 5000)
	write(t, root, "a.go", big)
	write(t, root, "b.go", big)
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(idx, 300)
	snips, used := m.Pack("foo", nil)
	if used > 300 {
		t.Fatalf("budget exceeded: %d", used)
	}
	if len(snips) != 1 {
		t.Fatalf("identical content should be deduplicated, got %d", len(snips))
	}
	if !snips[0].Truncated {
		t.Fatal("expected truncation")
	}
}

func TestReadCacheInvalidatesOnChange(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "x.go")
	if err := os.WriteFile(p, []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(idx, 1000)
	if got, _ := m.Read("x.go"); !strings.Contains(got, "package x") {
		t.Fatalf("read: %q", got)
	}
	if err := os.WriteFile(p, []byte("package y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Read("x.go"); !strings.Contains(got, "package y") {
		t.Fatalf("cache was stale: %q", got)
	}
}

func TestIgnoreNegationWithinDir(t *testing.T) {
	root := t.TempDir()
	write(t, root, "sub/.gitignore", "*.tmp\n!important.tmp\n")
	write(t, root, "sub/a.tmp", "x\n")
	write(t, root, "sub/important.tmp", "x\n")
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range idx.Files {
		seen[f.Rel] = true
	}
	if seen["sub/a.tmp"] {
		t.Fatal("a.tmp should be ignored")
	}
	if !seen["sub/important.tmp"] {
		t.Fatal("important.tmp should be kept")
	}
}

func TestBuildCachedReusesUnchangedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.go", "package a\n\nfunc A() {}\n")
	write(t, root, "b.go", "package a\n\nfunc B() {}\n")
	cachePath := filepath.Join(t.TempDir(), "index.json")

	first, err := BuildCached(root, nil, cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if first.Reused != 0 {
		t.Fatalf("first build reused %d", first.Reused)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("cache not written: %v", err)
	}
	second, err := BuildCached(root, nil, cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if second.Reused != len(second.Files) {
		t.Fatalf("second build reused %d of %d", second.Reused, len(second.Files))
	}
	write(t, root, "a.go", "package a\n\nfunc Changed() {}\n")
	third, err := BuildCached(root, nil, cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if third.Reused != len(third.Files)-1 {
		t.Fatalf("third build reused %d of %d", third.Reused, len(third.Files))
	}
	f, _ := third.Find("a.go")
	if !contains(f.Symbols, "Changed") {
		t.Fatalf("changed file not re-read: %v", f.Symbols)
	}
}

func TestBuildCachedIgnoresCorruptCache(t *testing.T) {
	root := t.TempDir()
	write(t, root, "x.go", "package x\n")
	cachePath := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(cachePath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	idx, err := BuildCached(root, nil, cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Reused != 0 || len(idx.Files) != 1 {
		t.Fatalf("corrupt cache was used: reused=%d files=%d", idx.Reused, len(idx.Files))
	}
}

func TestReferencesAndDependents(t *testing.T) {
	root := t.TempDir()
	write(t, root, "user/user.go", "package user\n\nfunc LoadUser() {}\n")
	write(t, root, "svc/svc.go", "package svc\n\nimport \"example.com/x/user\"\n\nfunc Serve() { user.LoadUser() }\n")
	write(t, root, "cmd/main.go", "package main\n\nimport \"example.com/x/user\"\n\nfunc main() {}\n")
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	refs := idx.References("LoadUser")
	if len(refs) != 1 || refs[0] != "user/user.go" {
		t.Fatalf("references: %v", refs)
	}
	if got := idx.References("loaduser"); len(got) != 1 {
		t.Fatalf("references should be case-insensitive: %v", got)
	}
	importers := idx.Importers("example.com/x/user")
	if len(importers) != 2 {
		t.Fatalf("importers: %v", importers)
	}
	deps := idx.Dependents("user/user.go")
	if !contains(deps, "svc/svc.go") || !contains(deps, "cmd/main.go") {
		t.Fatalf("dependents: %v", deps)
	}
	if imps := idx.ImportsOf("cmd/main.go"); len(imps) != 1 || imps[0] != "example.com/x/user" {
		t.Fatalf("imports: %v", imps)
	}
}

func TestPackBoostsReferenceFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, "core/engine.go", "package core\n\nfunc Widget() {}\n")
	write(t, root, "other/thing.go", "package other\n\nfunc Unrelated() {}\n")
	write(t, root, "use/consumer.go", "package use\n\nfunc Use() { Widget() }\n")
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(idx, 4000)
	snips, _ := m.Pack("widget behavior", nil)
	if len(snips) < 2 {
		t.Fatalf("expected several snippets: %v", snips)
	}
	if snips[0].Path != "core/engine.go" {
		t.Fatalf("declaring file should rank first: %v", snips)
	}
	seen := map[string]bool{}
	for _, s := range snips {
		seen[s.Path] = true
	}
	if !seen["use/consumer.go"] {
		t.Fatalf("referencing file missing: %v", snips)
	}
}

func contains(list []string, want string) bool {
	for _, x := range list {
		if x == want {
			return true
		}
	}
	return false
}
