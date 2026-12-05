package context

import (
	"path"
	"sort"
	"strings"
)

// Boundary is a detected architectural relationship worth attention.
type Boundary struct {
	Kind   string // import-cycle, test-imported-by-production, high-fan-in
	Detail string
	Files  []string
}

// buildGraph resolves imports to indexed files and records reverse edges.
// It runs after the file metadata is collected; with the persistent cache the
// only cost is this in-memory pass.
func (i *Index) buildGraph() {
	i.graph = map[string][]string{}
	i.reverse = map[string][]string{}
	for _, f := range i.Files {
		for _, imp := range f.Imports {
			for _, target := range i.resolveImport(f.Rel, imp) {
				i.graph[f.Rel] = appendUnique(i.graph[f.Rel], target)
				i.reverse[target] = appendUnique(i.reverse[target], f.Rel)
			}
		}
	}
}

// resolveImport maps an import string to indexed files. Go imports name a
// package directory; JS/Python imports may name a file or directory.
func (i *Index) resolveImport(from, imp string) []string {
	imp = strings.TrimSpace(imp)
	if imp == "" {
		return nil
	}
	// Relative imports resolve against the importing file's directory.
	if strings.HasPrefix(imp, "./") || strings.HasPrefix(imp, "../") {
		base := path.Join(path.Dir(from), imp)
		base = path.Clean(base)
		var out []string
		for _, f := range i.Files {
			if f.Rel == from {
				continue
			}
			if f.Rel == base || strings.HasPrefix(f.Rel, base+"/") {
				out = append(out, f.Rel)
			}
		}
		return dedupe(out, 100)
	}
	var out []string
	for _, f := range i.Files {
		if f.IsTest || f.Rel == from {
			// Test files are not part of a package's importable API, and a
			// file never imports itself.
			continue
		}
		dir := path.Dir(f.Rel)
		stem := strings.TrimSuffix(path.Base(f.Rel), path.Ext(f.Rel))
		// Directory/package matches apply to every language.
		if dir != "." && (strings.HasSuffix(imp, "/"+path.Base(dir)) || strings.HasSuffix(imp, "/"+dir)) {
			out = append(out, f.Rel)
			continue
		}
		// Stem matches only make sense for file-based imports.
		if stem != "" && stemLang(f.Lang) && strings.HasSuffix(imp, "/"+stem) {
			out = append(out, f.Rel)
		}
	}
	return dedupe(out, 100)
}

func stemLang(lang string) bool {
	switch lang {
	case "javascript", "typescript", "tsx", "jsx", "python", "vue", "svelte":
		return true
	}
	return false
}

// DependencyGraph returns a copy of the resolved import graph.
func (i *Index) DependencyGraph() map[string][]string {
	out := make(map[string][]string, len(i.graph))
	for k, v := range i.graph {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// Impact returns every file transitively depending on the changed files,
// excluding the changed files themselves (bounded BFS).
func (i *Index) Impact(changed []string) []string {
	if i == nil || len(i.reverse) == 0 {
		return nil
	}
	start := map[string]bool{}
	for _, c := range changed {
		start[path.Clean(strings.TrimPrefix(c, "./"))] = true
	}
	seen := map[string]bool{}
	queue := make([]string, 0, len(start))
	for c := range start {
		queue = append(queue, c)
	}
	var out []string
	for len(queue) > 0 && len(seen) < 5000 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range i.reverse[cur] {
			if seen[dep] || start[dep] {
				continue
			}
			seen[dep] = true
			out = append(out, dep)
			queue = append(queue, dep)
		}
	}
	sort.Strings(out)
	return out
}

// RelatedTests finds test files that cover the changed files: tests in the
// same directory, tests that import a changed file, and tests impacted by it.
func (i *Index) RelatedTests(changed []string) []string {
	if i == nil {
		return nil
	}
	dirs := map[string]bool{}
	set := map[string]bool{}
	for _, c := range changed {
		c = path.Clean(strings.TrimPrefix(c, "./"))
		dirs[path.Dir(c)] = true
		set[c] = true
	}
	for _, impact := range i.Impact(changed) {
		set[impact] = true
	}
	impactedDirs := map[string]bool{}
	for rel := range set {
		impactedDirs[path.Dir(rel)] = true
	}
	var out []string
	for _, f := range i.Files {
		if !f.IsTest {
			continue
		}
		dir := path.Dir(f.Rel)
		if dirs[dir] || impactedDirs[dir] {
			out = append(out, f.Rel)
			continue
		}
		for _, imp := range f.Imports {
			for target := range set {
				if strings.HasSuffix(imp, "/"+path.Base(path.Dir(target))) || strings.HasSuffix(imp, "/"+strings.TrimSuffix(path.Base(target), path.Ext(target))) {
					out = append(out, f.Rel)
				}
			}
		}
	}
	sort.Strings(out)
	return dedupe(out, 200)
}

// Boundaries reports architectural relationships: import cycles, production
// code importing tests, and files with unusually high fan-in.
//
// These are heuristics, not proofs of a design defect.
func (i *Index) Boundaries() []Boundary {
	if i == nil {
		return nil
	}
	var out []Boundary
	for _, cyc := range i.findCycles() {
		out = append(out, Boundary{Kind: "import-cycle", Detail: strings.Join(cyc, " → "), Files: cyc})
	}
	for _, f := range i.Files {
		if f.IsTest {
			continue
		}
		for _, imp := range f.Imports {
			base := path.Base(imp)
			var dirFiles []string
			allTests := true
			for _, g := range i.Files {
				if path.Base(path.Dir(g.Rel)) != base {
					continue
				}
				dirFiles = append(dirFiles, g.Rel)
				if !g.IsTest {
					allTests = false
				}
			}
			if len(dirFiles) > 0 && allTests {
				files := append([]string{f.Rel}, dirFiles...)
				sort.Strings(files)
				out = append(out, Boundary{Kind: "test-imported-by-production", Detail: imp, Files: files})
			}
		}
	}
	for target, importers := range i.reverse {
		if len(importers) >= 8 {
			files := append([]string(nil), importers...)
			sort.Strings(files)
			out = append(out, Boundary{Kind: "high-fan-in", Detail: target, Files: files})
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Kind != out[b].Kind {
			return out[a].Kind < out[b].Kind
		}
		return out[a].Detail < out[b].Detail
	})
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

func (i *Index) findCycles() [][]string {
	const white, grey, black = 0, 1, 2
	color := map[string]int{}
	var stack []string
	var cycles [][]string
	seen := map[string]bool{}
	var visit func(n string)
	visit = func(n string) {
		color[n] = grey
		stack = append(stack, n)
		for _, next := range i.graph[n] {
			switch color[next] {
			case white:
				visit(next)
			case grey:
				// Extract the cycle from the stack.
				for idx, s := range stack {
					if s == next {
						cyc := append([]string(nil), stack[idx:]...)
						key := cycleKey(cyc)
						if !seen[key] {
							seen[key] = true
							cycles = append(cycles, cyc)
						}
						break
					}
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
	}
	keys := make([]string, 0, len(i.graph))
	for k := range i.graph {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if color[k] == white {
			visit(k)
		}
	}
	sort.Slice(cycles, func(a, b int) bool { return len(cycles[a]) < len(cycles[b]) })
	if len(cycles) > 10 {
		cycles = cycles[:10]
	}
	return cycles
}

func cycleKey(cyc []string) string {
	if len(cyc) == 0 {
		return ""
	}
	best := 0
	for i, s := range cyc {
		if s < cyc[best] {
			best = i
		}
	}
	rot := append(append([]string(nil), cyc[best:]...), cyc[:best]...)
	return strings.Join(rot, ">")
}
