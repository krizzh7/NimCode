// Package context builds a lightweight index of the workspace and packs the
// most relevant files into a bounded context window.
//
// The index stores metadata only. File contents are read on demand and cached
// by modification time, so edits are picked up automatically and large
// repositories do not have to fit in memory.
package context

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxIndexFile  = 2 << 20
	maxContent    = 512 << 10
	tokenApprox   = 4 // bytes per token
	defaultBudget = 12000
)

// File is one indexed source file.
type File struct {
	Rel        string
	Abs        string
	Size       int64
	ModTime    time.Time
	Lang       string
	Lines      int
	Symbols    []string
	Imports    []string
	Hash       string
	IsTest     bool
	IsManifest bool
}

// Index is a snapshot of the workspace.
type Index struct {
	Root           string
	Files          []File
	byRel          map[string]int
	BuildSystems   []string
	TestFrameworks []string
	Duration       time.Duration
	TotalBytes     int64
	Skipped        int
	Reused         int

	symbols  map[string][]string
	imported map[string][]string
	graph    map[string][]string
	reverse  map[string][]string
}

// Build indexes root. exclude lists directory or file names skipped at any
// depth. .gitignore files are honored.
func Build(root string, exclude []string) (*Index, error) {
	return build(root, exclude, nil)
}

// BuildCached indexes root, reusing unchanged entries from a JSON cache at
// cachePath and writing the refreshed cache back. A missing or corrupt cache
// is ignored and a full build is performed.
func BuildCached(root string, exclude []string, cachePath string) (*Index, error) {
	c := loadCache(cachePath, root)
	idx, err := build(root, exclude, c)
	if err != nil {
		return nil, err
	}
	if cachePath != "" {
		_ = saveCache(cachePath, idx)
	}
	return idx, nil
}

func build(root string, exclude []string, cache *indexCache) (*Index, error) {
	start := time.Now()
	ig := newIgnore(root)
	idx := &Index{Root: root, byRel: map[string]int{}}
	seenSystem := map[string]bool{}
	seenTest := map[string]bool{}
	add := func(name, kind string) {
		switch kind {
		case "build":
			if !seenSystem[name] {
				seenSystem[name] = true
				idx.BuildSystems = append(idx.BuildSystems, name)
			}
		case "test":
			if !seenTest[name] {
				seenTest[name] = true
				idx.TestFrameworks = append(idx.TestFrameworks, name)
			}
		}
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			idx.Skipped++
			return nil
		}
		name := d.Name()
		if p != root && excludedName(exclude, name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			idx.Skipped++
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ig.Match(p, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() > maxIndexFile {
			idx.Skipped++
			return nil
		}
		lang := Language(name)
		manifest := isManifest(name)
		var f File
		reused := false
		if cache != nil {
			if cf, ok := cache.byRel[rel]; ok && cf.Size == info.Size() && cf.ModTime == info.ModTime().UnixNano() {
				f = File{
					Rel: rel, Abs: p, Size: info.Size(), ModTime: info.ModTime(),
					Lang: cf.Lang, Lines: cf.Lines, Symbols: cf.Symbols, Imports: cf.Imports,
					Hash: cf.Hash, IsTest: cf.IsTest, IsManifest: cf.IsManifest,
				}
				idx.Reused++
				reused = true
			}
		}
		if !reused {
			data, rerr := os.ReadFile(p)
			if rerr != nil || isBinary(data) {
				idx.Skipped++
				return nil
			}
			text := string(data)
			if len(text) > maxContent {
				text = text[:maxContent]
			}
			f = File{
				Rel:        rel,
				Abs:        p,
				Size:       info.Size(),
				ModTime:    info.ModTime(),
				Lang:       lang,
				Lines:      strings.Count(text, "\n") + 1,
				Symbols:    extractSymbols(lang, text),
				Imports:    extractImports(lang, text),
				Hash:       hash(text),
				IsTest:     isTestFile(rel),
				IsManifest: manifest,
			}
		}
		idx.byRel[rel] = len(idx.Files)
		idx.Files = append(idx.Files, f)
		idx.TotalBytes += info.Size()
		switch name {
		case "go.mod":
			add("Go modules", "build")
			add("go test", "test")
		case "package.json":
			add("npm", "build")
			add("npm test", "test")
		case "Cargo.toml":
			add("Cargo", "build")
			add("cargo test", "test")
		case "pyproject.toml", "setup.py", "requirements.txt":
			add("Python", "build")
			add("pytest", "test")
		case "CMakeLists.txt":
			add("CMake", "build")
			add("ctest", "test")
		case "Makefile":
			add("Make", "build")
		case "pom.xml":
			add("Maven", "build")
		case "build.gradle", "build.gradle.kts":
			add("Gradle", "build")
		}
		if strings.HasSuffix(name, "_test.go") {
			add("go test", "test")
		}
		if strings.HasSuffix(name, ".test.ts") || strings.HasSuffix(name, ".spec.ts") {
			add("jest/vitest", "test")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(idx.BuildSystems)
	sort.Strings(idx.TestFrameworks)
	idx.buildRefs()
	idx.Duration = time.Since(start)
	return idx, nil
}

// Find returns the indexed file with the given workspace-relative path.
func (i *Index) Find(rel string) (File, bool) {
	n, ok := i.byRel[filepath.ToSlash(rel)]
	if !ok {
		return File{}, false
	}
	return i.Files[n], true
}

// Languages counts indexed files by language.
func (i *Index) Languages() map[string]int {
	m := map[string]int{}
	for _, f := range i.Files {
		lang := f.Lang
		if lang == "" {
			lang = "config"
		}
		m[lang]++
	}
	return m
}

// Map renders the workspace as an indented tree with language annotations.
func (i *Index) Map(limit int) string {
	if limit <= 0 {
		limit = 400
	}
	type node struct {
		children map[string]*node
		file     *File
	}
	rootNode := &node{children: map[string]*node{}}
	for k := range i.Files {
		f := &i.Files[k]
		parts := strings.Split(f.Rel, "/")
		cur := rootNode
		for _, part := range parts[:len(parts)-1] {
			if cur.children[part] == nil {
				cur.children[part] = &node{children: map[string]*node{}}
			}
			cur = cur.children[part]
		}
		leaf := parts[len(parts)-1]
		cur.children[leaf] = &node{file: f}
	}
	var b strings.Builder
	count := 0
	var walk func(n *node, prefix string, depth int)
	walk = func(n *node, prefix string, depth int) {
		names := make([]string, 0, len(n.children))
		for name := range n.children {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if count >= limit {
				return
			}
			child := n.children[name]
			count++
			indent := strings.Repeat("  ", depth)
			if child.file != nil {
				lang := child.file.Lang
				if lang == "" {
					lang = "config"
				}
				fmt.Fprintf(&b, "%s%s  [%s, %d lines]\n", indent, name, lang, child.file.Lines)
			} else {
				fmt.Fprintf(&b, "%s%s/\n", indent, name)
				walk(child, prefix, depth+1)
			}
		}
	}
	walk(rootNode, "", 0)
	if count >= limit {
		b.WriteString("... (truncated)\n")
	}
	return b.String()
}

// Snippet is one file packed into the model context.
type Snippet struct {
	Path      string
	Lang      string
	Content   string
	Score     float64
	Tokens    int
	Truncated bool
}

type cacheEntry struct {
	mod  time.Time
	size int64
	text string
	hash string
}

// Manager scores files for a task and packs them into a token budget.
type Manager struct {
	Index  *Index
	Budget int
	mu     sync.Mutex
	cache  map[string]cacheEntry
}

// NewManager wraps an index with a token budget.
func NewManager(idx *Index, budget int) *Manager {
	// A zero budget means no NimCode-imposed limit. The model's own context
	// window still applies.
	return &Manager{Index: idx, Budget: budget, cache: map[string]cacheEntry{}}
}

// Read returns cached file content, refreshing it when the file changed.
func (m *Manager) Read(rel string) (string, error) {
	f, ok := m.Index.Find(rel)
	if !ok {
		return "", fmt.Errorf("%s is not indexed", rel)
	}
	info, err := os.Stat(f.Abs)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	c, ok := m.cache[rel]
	m.mu.Unlock()
	if ok && c.mod.Equal(info.ModTime()) && c.size == info.Size() {
		return c.text, nil
	}
	data, err := os.ReadFile(f.Abs)
	if err != nil {
		return "", err
	}
	if len(data) > maxContent {
		data = data[:maxContent]
	}
	text := string(data)
	m.mu.Lock()
	m.cache[rel] = cacheEntry{mod: info.ModTime(), size: info.Size(), text: text, hash: hash(text)}
	m.mu.Unlock()
	return text, nil
}

// Invalidate drops a cached file after an external modification.
func (m *Manager) Invalidate(rel string) {
	m.mu.Lock()
	delete(m.cache, rel)
	m.mu.Unlock()
}

// Pack selects the highest-scoring files for task within the budget.
// Pinned files (for example files the user named) are always considered first.
func (m *Manager) Pack(task string, pinned []string) ([]Snippet, int) {
	terms := taskTerms(task)
	scores := make(map[string]float64, len(m.Index.Files))
	for _, f := range m.Index.Files {
		scores[f.Rel] = staticScore(f, terms)
	}
	for _, p := range pinned {
		p = filepath.ToSlash(p)
		if _, ok := scores[p]; ok {
			scores[p] += 1000
		}
	}
	// Files that reference a symbol named in the task are likely related.
	boost := map[string]bool{}
	for _, term := range terms {
		for _, rel := range m.Index.References(term) {
			boost[rel] = true
		}
	}
	for rel := range boost {
		if _, ok := scores[rel]; ok {
			scores[rel] += 2
		}
	}
	for rel := range scores {
		text, err := m.Read(rel)
		if err != nil {
			continue
		}
		scores[rel] += contentScore(text, terms)
	}
	order := make([]string, 0, len(scores))
	for rel := range scores {
		order = append(order, rel)
	}
	sort.Slice(order, func(a, b int) bool {
		if scores[order[a]] == scores[order[b]] {
			return order[a] < order[b]
		}
		return scores[order[a]] > scores[order[b]]
	})
	var out []Snippet
	used := 0
	seenHash := map[string]bool{}
	for _, rel := range order {
		if scores[rel] <= 0 {
			break
		}
		f, _ := m.Index.Find(rel)
		text, err := m.Read(rel)
		if err != nil {
			continue
		}
		h := hash(text)
		if seenHash[h] {
			continue
		}
		maxTokens := 0
		if m.Budget > 0 {
			remaining := m.Budget - used
			if remaining < 32 {
				break
			}
			maxTokens = remaining
			if maxTokens > 2500 {
				maxTokens = 2500
			}
		}
		content, truncated := text, false
		if maxTokens > 0 {
			content, truncated = truncateTokens(text, maxTokens)
		}
		tokens := estimateTokens(content)
		if tokens < 8 {
			continue
		}
		seenHash[h] = true
		out = append(out, Snippet{Path: rel, Lang: f.Lang, Content: content, Score: scores[rel], Tokens: tokens, Truncated: truncated})
		used += tokens
	}
	return out, used
}

// Render formats packed snippets for display by /context.
func Render(snippets []Snippet, used int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "context: %d snippets, ~%d tokens\n", len(snippets), used)
	for _, s := range snippets {
		lang := s.Lang
		if lang == "" {
			lang = "text"
		}
		fmt.Fprintf(&b, "\n%s  (score %.1f, ~%d tokens%s)\n", s.Path, s.Score, s.Tokens, truncSuffix(s.Truncated))
		b.WriteString("```" + lang + "\n")
		b.WriteString(strings.TrimRight(s.Content, "\n"))
		b.WriteString("\n```\n")
	}
	return b.String()
}

// PromptBlock renders snippets for inclusion in a system or user message.
func PromptBlock(snippets []Snippet) string {
	var b strings.Builder
	for _, s := range snippets {
		lang := s.Lang
		if lang == "" {
			lang = "text"
		}
		fmt.Fprintf(&b, "### %s\n```%s\n%s\n```\n", s.Path, lang, strings.TrimRight(s.Content, "\n"))
		if s.Truncated {
			b.WriteString("(file truncated to fit the context budget)\n")
		}
	}
	return b.String()
}

func truncSuffix(t bool) string {
	if t {
		return ", truncated"
	}
	return ""
}

func estimateTokens(s string) int { return len(s)/tokenApprox + 1 }

func truncateTokens(s string, maxTokens int) (string, bool) {
	maxBytes := maxTokens*tokenApprox - 1
	if len(s) <= maxBytes {
		return s, false
	}
	suffix := "\n... (truncated)\n"
	cut := maxBytes - len(suffix)
	if cut < 0 {
		cut = 0
	}
	if i := strings.LastIndexByte(s[:cut], '\n'); i > cut/2 {
		cut = i + 1
	}
	return s[:cut] + suffix, true
}

var stopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "this": true, "that": true,
	"from": true, "into": true, "please": true, "make": true, "add": true, "fix": true,
	"bug": true, "code": true, "file": true, "files": true, "use": true, "using": true,
	"should": true, "would": true, "could": true, "need": true, "want": true, "when": true,
	"where": true, "what": true, "how": true, "why": true, "all": true, "any": true,
}

func taskTerms(task string) []string {
	raw := strings.FieldsFunc(strings.ToLower(task), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-')
	})
	seen := map[string]bool{}
	var out []string
	for _, t := range raw {
		t = strings.Trim(t, "-_")
		if len(t) < 3 || stopwords[t] || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

func staticScore(f File, terms []string) float64 {
	score := 0.0
	base := strings.ToLower(path.Base(f.Rel))
	lowerRel := strings.ToLower(f.Rel)
	symbols := strings.ToLower(strings.Join(f.Symbols, " "))
	for _, t := range terms {
		if base == t || strings.TrimSuffix(base, path.Ext(base)) == t {
			score += 8
		}
		for _, part := range strings.Split(lowerRel, "/") {
			if part == t {
				score += 4
			} else if strings.Contains(part, t) {
				score += 1.5
			}
		}
		if strings.Contains(symbols, t) {
			score += 3
		}
	}
	if f.IsManifest {
		score += 1
	}
	if f.IsTest && !taskMentionsTest(terms) {
		score -= 1
	}
	if score > 0 {
		// Prefer smaller, focused files slightly over huge ones.
		score += 0.5
	}
	return score
}

func taskMentionsTest(terms []string) bool {
	for _, t := range terms {
		if t == "test" || t == "tests" || t == "testing" {
			return true
		}
	}
	return false
}

func contentScore(text string, terms []string) float64 {
	score := 0.0
	lower := strings.ToLower(text)
	for _, t := range terms {
		n := strings.Count(lower, t)
		if n > 5 {
			n = 5
		}
		score += float64(n) * 0.6
	}
	return score
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

func isBinary(data []byte) bool {
	probe := data
	if len(probe) > 8192 {
		probe = probe[:8192]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

var langByExt = map[string]string{
	".go": "go", ".py": "python", ".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".ts": "typescript", ".tsx": "tsx", ".jsx": "jsx", ".rs": "rust", ".c": "c", ".h": "c",
	".cc": "cpp", ".cpp": "cpp", ".hpp": "cpp", ".java": "java", ".kt": "kotlin", ".rb": "ruby",
	".php": "php", ".cs": "csharp", ".swift": "swift", ".sh": "shell", ".bash": "shell",
	".zsh": "shell", ".sql": "sql", ".lua": "lua", ".pl": "perl", ".r": "r", ".scala": "scala",
	".html": "html", ".css": "css", ".scss": "scss", ".md": "markdown", ".yaml": "yaml",
	".yml": "yaml", ".toml": "toml", ".json": "json", ".xml": "xml", ".proto": "protobuf",
	".ex": "elixir", ".exs": "elixir", ".erl": "erlang", ".hs": "haskell", ".dart": "dart",
	".zig": "zig", ".nim": "nim", ".vue": "vue", ".svelte": "svelte",
}

// Language infers a language from a file name.
func Language(name string) string {
	return langByExt[strings.ToLower(filepath.Ext(name))]
}

func isManifest(name string) bool {
	switch name {
	case "go.mod", "go.sum", "package.json", "Cargo.toml", "pyproject.toml", "setup.py",
		"requirements.txt", "CMakeLists.txt", "Makefile", "pom.xml", "build.gradle",
		"build.gradle.kts", "composer.json", "Gemfile", "Dockerfile", "docker-compose.yml":
		return true
	}
	return false
}

func isTestFile(rel string) bool {
	base := path.Base(rel)
	if strings.HasSuffix(base, "_test.go") {
		return true
	}
	for _, marker := range []string{".test.", ".spec.", "_test.", "test_"} {
		if strings.Contains(base, marker) {
			return true
		}
	}
	return strings.Contains(rel, "/tests/") || strings.HasPrefix(rel, "tests/")
}

var (
	goSym    = regexp.MustCompile(`(?m)^\s*(?:func\s+(?:\([^)]*\)\s*)?|type\s+|const\s+|var\s+)([A-Z][A-Za-z0-9_]*)`)
	pySym    = regexp.MustCompile(`(?m)^\s*(?:class|def)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	jsSym    = regexp.MustCompile(`(?m)^\s*(?:export\s+)?(?:async\s+)?(?:function|class|const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	rustSym  = regexp.MustCompile(`(?m)^\s*(?:pub\s+)?(?:fn|struct|enum|trait|impl|mod)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	javaSym  = regexp.MustCompile(`(?m)^\s*(?:public|private|protected)?\s*(?:static\s+)?(?:class|interface|enum|record)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	goImport = regexp.MustCompile(`(?m)^\s*(?:import\s+)?"([^"]+)"`)
	pyImport = regexp.MustCompile(`(?m)^\s*(?:from\s+([A-Za-z0-9_.]+)\s+import|import\s+([A-Za-z0-9_.]+))`)
	jsImport = regexp.MustCompile(`(?m)(?:from\s+|require\()\s*["']([^"']+)["']`)
)

func extractSymbols(lang, text string) []string {
	var re *regexp.Regexp
	switch lang {
	case "go":
		re = goSym
	case "python":
		re = pySym
	case "javascript", "typescript", "tsx", "jsx", "vue", "svelte":
		re = jsSym
	case "rust":
		re = rustSym
	case "java", "kotlin", "csharp", "scala":
		re = javaSym
	default:
		return nil
	}
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, 200) {
		out = append(out, m[1])
	}
	return dedupe(out, 100)
}

func extractImports(lang, text string) []string {
	var re *regexp.Regexp
	switch lang {
	case "go":
		re = goImport
	case "python":
		re = pyImport
	case "javascript", "typescript", "tsx", "jsx":
		re = jsImport
	default:
		return nil
	}
	var out []string
	for _, m := range re.FindAllStringSubmatch(text, 100) {
		for _, g := range m[1:] {
			if g != "" {
				out = append(out, g)
			}
		}
	}
	return dedupe(out, 60)
}

func dedupe(in []string, max int) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) >= max {
			break
		}
	}
	return out
}

// --- persistent index cache ---

const cacheVersion = 1

type cachedFile struct {
	Rel        string   `json:"rel"`
	Size       int64    `json:"size"`
	ModTime    int64    `json:"mod_time"`
	Lang       string   `json:"lang"`
	Lines      int      `json:"lines"`
	Symbols    []string `json:"symbols,omitempty"`
	Imports    []string `json:"imports,omitempty"`
	Hash       string   `json:"hash"`
	IsTest     bool     `json:"is_test,omitempty"`
	IsManifest bool     `json:"is_manifest,omitempty"`
}

type indexCache struct {
	Version int          `json:"version"`
	Root    string       `json:"root"`
	Files   []cachedFile `json:"files"`
	byRel   map[string]cachedFile
}

// CachePath is a stable per-workspace index cache location under dataDir.
func CachePath(dataDir, root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return filepath.Join(dataDir, "cache", "index-"+hex.EncodeToString(sum[:6])+".json")
}

func loadCache(path, root string) *indexCache {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var c indexCache
	if err := json.Unmarshal(data, &c); err != nil || c.Version != cacheVersion || c.Root != root {
		return nil
	}
	c.byRel = make(map[string]cachedFile, len(c.Files))
	for _, f := range c.Files {
		c.byRel[f.Rel] = f
	}
	return &c
}

func saveCache(path string, idx *Index) error {
	c := indexCache{Version: cacheVersion, Root: idx.Root}
	for _, f := range idx.Files {
		c.Files = append(c.Files, cachedFile{
			Rel: f.Rel, Size: f.Size, ModTime: f.ModTime.UnixNano(), Lang: f.Lang,
			Lines: f.Lines, Symbols: f.Symbols, Imports: f.Imports, Hash: f.Hash,
			IsTest: f.IsTest, IsManifest: f.IsManifest,
		})
	}
	data, err := json.Marshal(&c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".index-*")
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
	return os.Rename(name, path)
}

// --- cross-file references ---

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// buildRefs constructs symbol and import reverse indexes from file metadata.
func (i *Index) buildRefs() {
	i.symbols = map[string][]string{}
	i.imported = map[string][]string{}
	for _, f := range i.Files {
		for _, s := range f.Symbols {
			k := strings.ToLower(s)
			i.symbols[k] = appendUnique(i.symbols[k], f.Rel)
		}
		for _, imp := range f.Imports {
			i.imported[imp] = appendUnique(i.imported[imp], f.Rel)
		}
	}
	i.buildGraph()
}

// References returns the files that declare a symbol (case-insensitive).
func (i *Index) References(symbol string) []string {
	if i == nil || i.symbols == nil {
		return nil
	}
	return append([]string(nil), i.symbols[strings.ToLower(strings.TrimSpace(symbol))]...)
}

// Importers returns the files importing a module path exactly.
func (i *Index) Importers(module string) []string {
	if i == nil || i.imported == nil {
		return nil
	}
	return append([]string(nil), i.imported[module]...)
}

// ImportsOf returns the imports recorded for a file.
func (i *Index) ImportsOf(rel string) []string {
	f, ok := i.Find(rel)
	if !ok {
		return nil
	}
	return append([]string(nil), f.Imports...)
}

// Dependents returns files whose imports refer to rel by path, package
// directory, or base name.
func (i *Index) Dependents(rel string) []string {
	if i == nil {
		return nil
	}
	ext := path.Ext(rel)
	base := strings.TrimSuffix(path.Base(rel), ext)
	dir := path.Dir(rel)
	targets := []string{rel, strings.TrimSuffix(rel, ext), base}
	if dir != "." {
		targets = append(targets, dir, path.Base(dir))
	}
	var out []string
	for _, f := range i.Files {
		if f.Rel == rel {
			continue
		}
		for _, imp := range f.Imports {
			for _, target := range targets {
				if target != "" && target != "." && strings.HasSuffix(imp, target) {
					out = appendUnique(out, f.Rel)
				}
			}
		}
	}
	return out
}

func excludedName(list []string, name string) bool {
	for _, x := range list {
		if x == name {
			return true
		}
	}
	return false
}

// --- .gitignore ---

type ignoreRule struct {
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

type ignoreSet struct {
	root  string
	mu    sync.Mutex
	cache map[string][]ignoreRule
}

func newIgnore(root string) *ignoreSet {
	return &ignoreSet{root: root, cache: map[string][]ignoreRule{}}
}

// rulesFor returns all rules that apply to entries directly inside dir,
// inherited from the root down.
func (ig *ignoreSet) rulesFor(dir string) []ignoreRule {
	ig.mu.Lock()
	defer ig.mu.Unlock()
	return ig.rulesLocked(dir)
}

func (ig *ignoreSet) rulesLocked(dir string) []ignoreRule {
	if r, ok := ig.cache[dir]; ok {
		return r
	}
	var inherited []ignoreRule
	if dir != ig.root {
		inherited = ig.rulesLocked(filepath.Dir(dir))
	}
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		ig.cache[dir] = inherited
		return inherited
	}
	relDir, _ := filepath.Rel(ig.root, dir)
	relDir = filepath.ToSlash(relDir)
	if relDir == "." {
		relDir = ""
	}
	combined := append([]ignoreRule(nil), inherited...)
	for _, line := range strings.Split(string(data), "\n") {
		if r, ok := parseIgnoreLine(line, relDir); ok {
			combined = append(combined, r)
		}
	}
	ig.cache[dir] = combined
	return combined
}

// Match reports whether abs is ignored, honoring negation in order.
func (ig *ignoreSet) Match(abs string, isDir bool) bool {
	rel, err := filepath.Rel(ig.root, abs)
	if err != nil || rel == "." {
		return false
	}
	rel = filepath.ToSlash(rel)
	rules := ig.rulesFor(filepath.Dir(abs))
	ignored := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		if r.re.MatchString(rel) {
			ignored = !r.negate
		}
	}
	return ignored
}

func parseIgnoreLine(line, base string) (ignoreRule, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ignoreRule{}, false
	}
	negate := false
	if strings.HasPrefix(line, "!") {
		negate = true
		line = strings.TrimPrefix(line, "!")
	} else if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	dirOnly := strings.HasSuffix(line, "/")
	line = strings.TrimSuffix(line, "/")
	anchored := strings.HasPrefix(line, "/") || strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	if line == "" {
		return ignoreRule{}, false
	}
	prefix := "^"
	if base != "" {
		prefix += regexp.QuoteMeta(base) + "/"
	}
	body := globToRegexp(line)
	var expr string
	if anchored {
		expr = prefix + body + "$"
	} else {
		expr = prefix + `(?:.*/)?` + body + "$"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return ignoreRule{}, false
	}
	return ignoreRule{re: re, negate: negate, dirOnly: dirOnly}, true
}

func globToRegexp(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch c {
		case '*':
			if i+1 < len(p) && p[i+1] == '*' {
				if i+2 < len(p) && p[i+2] == '/' {
					b.WriteString(`(?:.*/)?`)
					i += 2
				} else {
					b.WriteString(`.*`)
					i++
				}
			} else {
				b.WriteString(`[^/]*`)
			}
		case '?':
			b.WriteString(`[^/]`)
		case '[':
			j := i + 1
			if j < len(p) && (p[j] == '!' || p[j] == '^') {
				j++
			}
			if j < len(p) && p[j] == ']' {
				j++
			}
			for j < len(p) && p[j] != ']' {
				j++
			}
			if j >= len(p) {
				b.WriteString(`\[`)
				continue
			}
			class := p[i+1 : j]
			class = strings.Replace(class, "!", "^", 1)
			b.WriteString("[" + class + "]")
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}
