package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nimcode/nimcode/internal/diff"
)

const maxReadBytes = 1 << 20

func readFileSpec() spec {
	return spec{
		name:        "read_file",
		description: "Read a UTF-8 text file from the workspace. Optionally select a 1-based inclusive line range.",
		class:       permissionsClassRead,
		params: objectSchema(map[string]any{
			"path":       stringProp("workspace-relative or absolute path inside the workspace"),
			"start_line": intProp("first line to return (1-based, inclusive)"),
			"end_line":   intProp("last line to return (1-based, inclusive)"),
		}, "path"),
		run: runReadFile,
	}
}

func runReadFile(_ context.Context, e *Executor, args map[string]any) (Result, error) {
	abs, err := e.WS.Resolve(str(args, "path"))
	if err != nil {
		return Result{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{}, err
	}
	if info.IsDir() {
		return Result{}, fmt.Errorf("%s is a directory; use list_files", str(args, "path"))
	}
	if info.Size() > maxReadBytes {
		return Result{}, fmt.Errorf("%s is %d bytes; the read limit is %d", str(args, "path"), info.Size(), maxReadBytes)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Result{}, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return Result{}, errors.New("file appears to be binary")
	}
	text := string(data)
	start, hasStart := optInt(args, "start_line")
	end, hasEnd := optInt(args, "end_line")
	if hasStart || hasEnd {
		lines := strings.Split(text, "\n")
		if !hasStart {
			start = 1
		}
		if !hasEnd {
			end = len(lines)
		}
		if start < 1 {
			start = 1
		}
		if end > len(lines) {
			end = len(lines)
		}
		if start > end || start > len(lines) {
			return Result{}, fmt.Errorf("invalid line range %d-%d (file has %d lines)", start, end, len(lines))
		}
		text = strings.Join(lines[start-1:end], "\n")
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text = fmt.Sprintf("[%s lines %d-%d of %d]\n%s", str(args, "path"), start, end, len(lines), text)
	}
	return Result{Output: text}, nil
}

func writeFileSpec() spec {
	return spec{
		name:        "write_file",
		description: "Create or completely replace a file in the workspace. Parent directories are created.",
		class:       permissionsClassWrite,
		params: objectSchema(map[string]any{
			"path":    stringProp("path inside the workspace"),
			"content": stringProp("complete new file content"),
		}, "path", "content"),
		run: runWriteFile,
	}
}

func runWriteFile(_ context.Context, e *Executor, args map[string]any) (Result, error) {
	path := str(args, "path")
	content := str(args, "content")
	abs, err := e.WS.Resolve(path)
	if err != nil {
		return Result{}, err
	}
	old, existed, err := readExisting(abs)
	if err != nil {
		return Result{}, err
	}
	if existed && old == content {
		return Result{Output: path + " unchanged"}, nil
	}
	if err := writeAtomic(e, abs, []byte(content)); err != nil {
		return Result{}, err
	}
	d, _ := diff.Unified(path, old, content)
	action := "created"
	if existed {
		action = "updated"
	}
	return Result{
		Output: fmt.Sprintf("%s %s (%d bytes)", action, path, len(content)),
		Diff:   d,
	}, nil
}

func editFileSpec() spec {
	return spec{
		name:        "edit_file",
		description: "Replace one exact occurrence of old_text with new_text in a workspace file. Fails if old_text is missing or appears more than once.",
		class:       permissionsClassWrite,
		params: objectSchema(map[string]any{
			"path":     stringProp("path inside the workspace"),
			"old_text": stringProp("exact text to replace; must occur exactly once"),
			"new_text": stringProp("replacement text"),
		}, "path", "old_text", "new_text"),
		run: runEditFile,
	}
}

func runEditFile(_ context.Context, e *Executor, args map[string]any) (Result, error) {
	path := str(args, "path")
	oldText := str(args, "old_text")
	newText := str(args, "new_text")
	if oldText == "" {
		return Result{}, errors.New("old_text is empty; use write_file to create a file")
	}
	abs, err := e.WS.Resolve(path)
	if err != nil {
		return Result{}, err
	}
	old, existed, err := readExisting(abs)
	if err != nil {
		return Result{}, err
	}
	if !existed {
		return Result{}, fmt.Errorf("%s does not exist", path)
	}
	count := strings.Count(old, oldText)
	if count == 0 {
		return Result{}, fmt.Errorf("old_text was not found in %s", path)
	}
	if count > 1 {
		return Result{}, fmt.Errorf("old_text occurs %d times in %s; include more context to make it unique", count, path)
	}
	updated := strings.Replace(old, oldText, newText, 1)
	if err := writeAtomic(e, abs, []byte(updated)); err != nil {
		return Result{}, err
	}
	d, _ := diff.Unified(path, old, updated)
	return Result{Output: "edited " + path, Diff: d}, nil
}

func listFilesSpec() spec {
	return spec{
		name:        "list_files",
		description: "List files and directories in the workspace, optionally with a maximum depth.",
		class:       permissionsClassRead,
		params: objectSchema(map[string]any{
			"path":      stringProp("directory to list; defaults to the workspace root"),
			"max_depth": intProp("maximum depth relative to path (default 2)"),
		}),
		run: runListFiles,
	}
}

func runListFiles(_ context.Context, e *Executor, args map[string]any) (Result, error) {
	start := e.WS.Root
	if p, ok := optStr(args, "path"); ok {
		abs, err := e.WS.Resolve(p)
		if err != nil {
			return Result{}, err
		}
		start = abs
	}
	info, err := os.Stat(start)
	if err != nil {
		return Result{}, err
	}
	if !info.IsDir() {
		return Result{}, fmt.Errorf("%s is not a directory", start)
	}
	depth := intArg(args, "max_depth", 2)
	if depth < 1 {
		depth = 1
	}
	if depth > 10 {
		depth = 10
	}
	baseDepth := strings.Count(start, string(filepath.Separator))
	var lines []string
	truncated := false
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p != start && excluded(e.Exclude, d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(start, p)
		if rel == "." {
			return nil
		}
		if strings.Count(p, string(filepath.Separator))-baseDepth >= depth && d.IsDir() {
			return filepath.SkipDir
		}
		suffix := ""
		if d.IsDir() {
			suffix = "/"
		}
		lines = append(lines, filepath.ToSlash(rel)+suffix)
		if len(lines) >= 1000 {
			truncated = true
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	sort.Strings(lines)
	out := strings.Join(lines, "\n")
	if out == "" {
		out = "(empty directory)"
	}
	return Result{Output: out, Truncated: truncated}, nil
}

func searchFilesSpec() spec {
	return spec{
		name:        "search_files",
		description: "Search workspace text files with a Go regular expression. Returns file:line matches.",
		class:       permissionsClassRead,
		params: objectSchema(map[string]any{
			"pattern": stringProp("regular expression"),
			"path":    stringProp("file or directory to search; defaults to the workspace root"),
		}, "pattern"),
		run: runSearchFiles,
	}
}

func runSearchFiles(ctx context.Context, e *Executor, args map[string]any) (Result, error) {
	re, err := regexp.Compile(str(args, "pattern"))
	if err != nil {
		return Result{}, fmt.Errorf("invalid pattern: %w", err)
	}
	start := e.WS.Root
	if p, ok := optStr(args, "path"); ok {
		abs, err := e.WS.Resolve(p)
		if err != nil {
			return Result{}, err
		}
		start = abs
	}
	const maxMatches = 200
	var out []string
	err = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p != start && excluded(e.Exclude, d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxReadBytes {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			line := sc.Text()
			if strings.IndexByte(line, 0) >= 0 {
				break
			}
			if re.MatchString(line) {
				rel, _ := filepath.Rel(e.WS.Root, p)
				text := strings.TrimSpace(line)
				if len(text) > 240 {
					text = text[:240] + "…"
				}
				out = append(out, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), lineNo, text))
				if len(out) >= maxMatches {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil && err != filepath.SkipAll {
		return Result{}, err
	}
	if len(out) == 0 {
		return Result{Output: "no matches"}, nil
	}
	return Result{Output: strings.Join(out, "\n"), Truncated: len(out) >= maxMatches}, nil
}

func readExisting(abs string) (string, bool, error) {
	info, err := os.Stat(abs)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.IsDir() {
		return "", false, fmt.Errorf("%s is a directory", abs)
	}
	if info.Size() > maxReadBytes {
		return "", false, fmt.Errorf("%s is too large to edit (%d bytes)", abs, info.Size())
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// writeAtomic writes through a temporary file in the destination directory and
// renames it into place. The destination is re-resolved immediately before the
// write so a swapped parent symlink is detected.
func writeAtomic(e *Executor, abs string, data []byte) error {
	recheck, err := e.WS.Resolve(abs)
	if err != nil || recheck != abs {
		if err == nil {
			err = errors.New("path changed during operation")
		}
		return err
	}
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(abs); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a directory", abs)
	}
	tmp, err := os.CreateTemp(dir, ".nimcode-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpName, abs)
}

func excluded(list []string, name string) bool {
	for _, x := range list {
		if x == name {
			return true
		}
	}
	return false
}
