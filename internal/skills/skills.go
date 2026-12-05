// Package skills loads user-authored Markdown instruction files.
//
// Skills are untrusted project content: they are never applied implicitly.
// The user activates one explicitly for the next request.
package skills

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill is one instruction file.
type Skill struct {
	Name        string
	Description string
	Body        string
	Path        string
}

// Set is a named collection of skills.
type Set struct {
	byName map[string]Skill
}

// Load reads *.md files from dirs. Later directories win only when their path
// sorts earlier; missing directories are ignored.
func Load(dirs []string) (*Set, []error) {
	set := &Set{byName: map[string]Skill{}}
	var errs []error
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !os.IsNotExist(err) {
				errs = append(errs, err)
			}
			continue
		}
		for _, en := range entries {
			if en.IsDir() || !strings.HasSuffix(strings.ToLower(en.Name()), ".md") {
				continue
			}
			p := filepath.Join(dir, en.Name())
			data, err := os.ReadFile(p)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if len(data) > 64<<10 {
				continue
			}
			name := strings.ToLower(strings.TrimSuffix(en.Name(), filepath.Ext(en.Name())))
			if prev, ok := set.byName[name]; ok && prev.Path <= p {
				continue
			}
			set.byName[name] = Skill{Name: name, Description: describe(string(data)), Body: string(data), Path: p}
		}
	}
	return set, errs
}

func describe(body string) string {
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || t == "---" || strings.HasPrefix(t, "#") {
			continue
		}
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "description:") {
			return strings.TrimSpace(t[len("description:"):])
		}
		if strings.HasPrefix(low, "name:") {
			continue
		}
		return t
	}
	return ""
}

// Names returns skill names sorted.
func (s *Set) Names() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.byName))
	for n := range s.byName {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// List returns skills sorted by name.
func (s *Set) List() []Skill {
	var out []Skill
	for _, n := range s.Names() {
		out = append(out, s.byName[n])
	}
	return out
}

// Get finds a skill case-insensitively.
func (s *Set) Get(name string) (Skill, bool) {
	if s == nil {
		return Skill{}, false
	}
	sk, ok := s.byName[strings.ToLower(strings.TrimSpace(name))]
	return sk, ok
}

// Count returns the number of skills.
func (s *Set) Count() int {
	if s == nil {
		return 0
	}
	return len(s.byName)
}

// Prompt wraps a skill for injection into the next request.
func (s *Set) Prompt(name string) (string, bool) {
	sk, ok := s.Get(name)
	if !ok {
		return "", false
	}
	return "Follow this project skill for the current request.\n\n[skill: " + sk.Name + "]\n" + strings.TrimSpace(sk.Body), true
}
