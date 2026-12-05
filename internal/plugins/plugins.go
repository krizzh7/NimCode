// Package plugins loads executable workspace extensions.
//
// A plugin is an executable file under .nimcode/plugins/. It becomes a tool
// named plugin_<name> that receives one string argument and the workspace as
// its working directory. Plugin calls are permission-gated, time-bounded,
// output-bounded, and do not inherit provider credentials.
package plugins

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/sandbox"
	"github.com/nimcode/nimcode/internal/tools"
)

// Plugin is one discovered executable.
type Plugin struct {
	Name        string
	Description string
	Path        string
}

// Set is a loaded plugin collection.
type Set struct{ list []Plugin }

// Load discovers executable regular files in dir. Missing directories are
// empty. Non-executable files and symlinks are skipped.
func Load(dir string) (*Set, []error) {
	set := &Set{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return set, nil
		}
		return set, []error{err}
	}
	var errs []error
	seen := map[string]bool{}
	for _, en := range entries {
		if en.IsDir() {
			continue
		}
		info, err := en.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			continue
		}
		name := sanitize(en.Name())
		if seen[name] {
			errs = append(errs, fmt.Errorf("duplicate plugin name %q", name))
			continue
		}
		seen[name] = true
		p := Plugin{Name: name, Path: filepath.Join(dir, en.Name()), Description: describe(filepath.Join(dir, en.Name()))}
		set.list = append(set.list, p)
	}
	sort.Slice(set.list, func(i, j int) bool { return set.list[i].Name < set.list[j].Name })
	return set, errs
}

func describe(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		if strings.HasPrefix(line, "# description:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# description:"))
		}
		if !strings.HasPrefix(line, "#") && strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "#!") {
			break
		}
	}
	return ""
}

func sanitize(name string) string {
	name = strings.ToLower(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

// List returns plugins sorted by name.
func (s *Set) List() []Plugin {
	if s == nil {
		return nil
	}
	return append([]Plugin(nil), s.list...)
}

// Count returns the number of plugins.
func (s *Set) Count() int {
	if s == nil {
		return 0
	}
	return len(s.list)
}

// Tools converts plugins into executor tools. timeout bounds each call and
// scrub lists environment variables withheld from plugin processes.
func (s *Set) Tools(scrub []string, timeout time.Duration, workdir string) []tools.ExternalTool {
	if s == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var out []tools.ExternalTool
	for _, p := range s.list {
		plug := p
		desc := plug.Description
		if desc == "" {
			desc = "Workspace plugin"
		}
		out = append(out, tools.ExternalTool{
			Def: provider.ToolDef{
				Name:        "plugin_" + plug.Name,
				Description: desc + " [plugin]",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"input": map[string]any{"type": "string", "description": "single argument passed to the plugin"},
					},
				},
			},
			Class: permissions.ClassExec, Owner: "plugin:" + plug.Name,
			Run: func(ctx context.Context, args map[string]any) (tools.Result, error) {
				input, _ := args["input"].(string)
				return run(ctx, plug, input, scrub, timeout, workdir)
			},
		})
	}
	return out
}

func run(ctx context.Context, p Plugin, input string, scrub []string, timeout time.Duration, workdir string) (tools.Result, error) {
	r := &sandbox.Runner{
		Dir: workdir, Timeout: timeout, MaxBytes: 128 << 10, Shell: "bash", ScrubEnv: scrub,
	}
	res := r.Run(ctx, shellQuote(p.Path)+" "+shellQuote(input))
	out := strings.TrimRight(res.Stdout, "\n")
	if strings.TrimSpace(res.Stderr) != "" {
		out = strings.TrimRight(out, "\n") + "\nstderr:\n" + res.Stderr
	}
	code := res.ExitCode
	result := tools.Result{Output: out, ExitCode: &code, Duration: res.Duration, Truncated: res.Truncated}
	switch {
	case res.TimedOut:
		return result, fmt.Errorf("plugin %s timed out after %s", p.Name, timeout)
	case res.Cancelled:
		return result, fmt.Errorf("plugin %s was cancelled", p.Name)
	case res.ExitCode != 0:
		return result, fmt.Errorf("plugin %s exited with code %d", p.Name, res.ExitCode)
	}
	return result, nil
}

// shellQuote makes an arbitrary string a single safe shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
