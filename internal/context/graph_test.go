package context

import (
	"strings"
	"testing"
)

func buildIndex(t *testing.T, files map[string]string) *Index {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		write(t, root, rel, content)
	}
	idx, err := Build(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

func TestDependencyGraphAndImpact(t *testing.T) {
	idx := buildIndex(t, map[string]string{
		"core/core.go":       "package core\n\nfunc Core() {}\n",
		"mid/mid.go":         "package mid\n\nimport \"example.com/x/core\"\n\nfunc Mid() { core.Core() }\n",
		"top/top.go":         "package top\n\nimport \"example.com/x/mid\"\n\nfunc Top() { mid.Mid() }\n",
		"unrelated/other.go": "package unrelated\n\nfunc Other() {}\n",
	})
	g := idx.DependencyGraph()
	if !contains(g["mid/mid.go"], "core/core.go") {
		t.Fatalf("mid→core edge missing: %v", g)
	}
	if !contains(g["top/top.go"], "mid/mid.go") {
		t.Fatalf("top→mid edge missing: %v", g)
	}
	impact := idx.Impact([]string{"core/core.go"})
	if !contains(impact, "mid/mid.go") || !contains(impact, "top/top.go") {
		t.Fatalf("impact: %v", impact)
	}
	if contains(impact, "unrelated/other.go") {
		t.Fatalf("unrelated file impacted: %v", impact)
	}
	if contains(impact, "core/core.go") {
		t.Fatalf("changed file should not be in its own impact set: %v", impact)
	}
}

func TestRelatedTests(t *testing.T) {
	idx := buildIndex(t, map[string]string{
		"core/core.go":        "package core\n\nfunc Core() {}\n",
		"core/core_test.go":   "package core\n\nfunc TestCore(t *testing.T) {}\n",
		"mid/mid.go":          "package mid\n\nimport \"example.com/x/core\"\n",
		"mid/mid_test.go":     "package mid\n\nfunc TestMid(t *testing.T) {}\n",
		"other/other_test.go": "package other\n\nfunc TestOther(t *testing.T) {}\n",
	})
	tests := idx.RelatedTests([]string{"core/core.go"})
	if !contains(tests, "core/core_test.go") {
		t.Fatalf("same-package test missing: %v", tests)
	}
	if !contains(tests, "mid/mid_test.go") {
		t.Fatalf("dependent test missing: %v", tests)
	}
	if contains(tests, "other/other_test.go") {
		t.Fatalf("unrelated test included: %v", tests)
	}
}

func TestBoundariesImportCycle(t *testing.T) {
	idx := buildIndex(t, map[string]string{
		"a/a.go": "package a\n\nimport \"example.com/x/b\"\n",
		"b/b.go": "package b\n\nimport \"example.com/x/a\"\n",
	})
	found := false
	for _, b := range idx.Boundaries() {
		if b.Kind == "import-cycle" {
			found = true
			joined := strings.Join(b.Files, ",")
			if !strings.Contains(joined, "a/a.go") || !strings.Contains(joined, "b/b.go") {
				t.Fatalf("cycle members: %v", b.Files)
			}
		}
	}
	if !found {
		t.Fatalf("no cycle reported: %+v", idx.Boundaries())
	}
}

func TestBoundariesHighFanIn(t *testing.T) {
	files := map[string]string{"hub/hub.go": "package hub\n\nfunc Hub() {}\n"}
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		files[n+"/x.go"] = "package " + n + "\n\nimport \"example.com/x/hub\"\n"
	}
	idx := buildIndex(t, files)
	found := false
	for _, b := range idx.Boundaries() {
		if b.Kind == "high-fan-in" && b.Detail == "hub/hub.go" && len(b.Files) >= 8 {
			found = true
		}
	}
	if !found {
		t.Fatalf("high fan-in not reported: %+v", idx.Boundaries())
	}
}

func TestBoundariesTestImportedByProduction(t *testing.T) {
	idx := buildIndex(t, map[string]string{
		"tests/helper_test.go": "package tests\n\nfunc Helper() {}\n",
		"prod/prod.go":         "package prod\n\nimport \"example.com/x/tests\"\n",
	})
	found := false
	for _, b := range idx.Boundaries() {
		if b.Kind == "test-imported-by-production" && b.Detail == "example.com/x/tests" {
			found = true
			if !contains(b.Files, "tests/helper_test.go") || !contains(b.Files, "prod/prod.go") {
				t.Fatalf("boundary files: %v", b.Files)
			}
		}
	}
	if !found {
		t.Fatalf("boundary not reported: %+v", idx.Boundaries())
	}
}

func TestImportsDoNotResolveToTestFiles(t *testing.T) {
	idx := buildIndex(t, map[string]string{
		"pkg/lib.go":      "package pkg\n\nfunc Lib() {}\n",
		"pkg/lib_test.go": "package pkg\n\nfunc TestLib(t *testing.T) {}\n",
		"use/use.go":      "package use\n\nimport \"example.com/x/pkg\"\n",
	})
	g := idx.DependencyGraph()
	if !contains(g["use/use.go"], "pkg/lib.go") {
		t.Fatalf("package import missing: %v", g["use/use.go"])
	}
	if contains(g["use/use.go"], "pkg/lib_test.go") {
		t.Fatalf("import resolved to a test file: %v", g["use/use.go"])
	}
	for _, b := range idx.Boundaries() {
		if b.Kind == "test-imported-by-production" {
			t.Fatalf("false positive boundary: %+v", b)
		}
	}
}

func TestGraphSurvivesCachedRebuild(t *testing.T) {
	root := t.TempDir()
	write(t, root, "core/core.go", "package core\n\nfunc Core() {}\n")
	write(t, root, "use/use.go", "package use\n\nimport \"example.com/x/core\"\n")
	cachePath := t.TempDir() + "/idx.json"
	if _, err := BuildCached(root, nil, cachePath); err != nil {
		t.Fatal(err)
	}
	idx, err := BuildCached(root, nil, cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if idx.Reused != 2 {
		t.Fatalf("expected a fully cached rebuild, reused %d", idx.Reused)
	}
	if impact := idx.Impact([]string{"core/core.go"}); !contains(impact, "use/use.go") {
		t.Fatalf("graph missing after cached rebuild: %v", impact)
	}
}
