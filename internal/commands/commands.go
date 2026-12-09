// Package commands parses and describes the slash-command language.
package commands

import (
	"sort"
	"strings"
)

// Command is a parsed slash command.
type Command struct {
	Name string
	Args []string
	Raw  string
}

// Parse splits a slash command. It reports false when input is not a command.
func Parse(input string) (Command, bool) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "/") {
		return Command{}, false
	}
	raw := trimmed
	fields := splitFields(strings.TrimPrefix(trimmed, "/"))
	if len(fields) == 0 {
		return Command{}, false
	}
	return Command{Name: strings.ToLower(fields[0]), Args: fields[1:], Raw: raw}, true
}

// splitFields splits on whitespace while honoring single and double quotes.
func splitFields(s string) []string {
	var out []string
	var b strings.Builder
	quote := rune(0)
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t' || r == '\n':
			flush()
		default:
			b.WriteRune(r)
		}
	}
	flush()
	return out
}

// Spec describes a command for help and completion.
type Spec struct {
	Name    string
	Usage   string
	Help    string
	Aliases []string
}

// Specs is the command catalog.
var Specs = []Spec{
	{Name: "help", Usage: "/help", Help: "show commands and keybindings"},
	{Name: "model", Usage: "/model [list|current|add <name>|--force <name>|<name>]", Help: "show, register, or switch the model"},
	{Name: "provider", Usage: "/provider [name]", Help: "show or switch the provider (restarts the client)"},
	{Name: "theme", Usage: "/theme [mocha|tokyo|mono]", Help: "switch the color theme"},
	{Name: "agent", Usage: "/agent", Help: "enter autonomous agent mode"},
	{Name: "plan", Usage: "/plan", Help: "read-only planning mode"},
	{Name: "ask", Usage: "/ask", Help: "read-only question mode"},
	{Name: "review", Usage: "/review", Help: "review current changes"},
	{Name: "context", Usage: "/context [task]", Help: "show the context that would be sent for a task"},
	{Name: "map", Usage: "/map", Help: "show the workspace structure"},
	{Name: "projects", Usage: "/projects", Help: "list the workspace and recent projects/sessions"},
	{Name: "tools", Usage: "/tools", Help: "list the available tools and their permission classes"},
	{Name: "run", Usage: "/run <command>", Help: "execute a shell command through the permission engine"},
	{Name: "about", Usage: "/about", Help: "version, workspace, provider, and license"},
	{Name: "deps", Usage: "/deps [file]", Help: "dependency graph, impact, and related tests"},
	{Name: "diff", Usage: "/diff", Help: "show the uncommitted Git diff"},
	{Name: "git", Usage: "/git [status|log|branch|branches|stage|unstage|switch|create]", Help: "Git status, log, branches, staging, or branch switching"},
	{Name: "commit", Usage: "/commit <message>", Help: "stage all changes and commit"},
	{Name: "checkpoint", Usage: "/checkpoint [list|restore <id>]", Help: "create or restore a Git checkpoint"},
	{Name: "recover", Usage: "/recover", Help: "inspect and restore files from a failed task"},
	{Name: "team", Usage: "/team <task>", Help: "run the specialist agent pipeline (plan, implement, review, verify, audit)"},
	{Name: "verify", Usage: "/verify [fix] [max=N]", Help: "run the project's tests and optionally repair failures"},
	{Name: "memory", Usage: "/memory [list|add|search|confirm|reject|correct|delete|context]", Help: "inspect and manage project memory"},
	{Name: "init", Usage: "/init", Help: "create NIMCODE.md project instructions"},
	{Name: "mcp", Usage: "/mcp [list|add|remove]", Help: "manage Model Context Protocol servers"},
	{Name: "plugins", Usage: "/plugins", Help: "list loaded workspace plugins"},
	{Name: "skills", Usage: "/skills", Help: "list available project skills"},
	{Name: "skill", Usage: "/skill <name|off>", Help: "apply a skill to the next request"},
	{Name: "runs", Usage: "/runs", Help: "show execution summaries for recent runs"},
	{Name: "benchmark", Usage: "/benchmark [run|model|history]", Help: "run or inspect repeatable benchmark suites"},
	{Name: "compare", Usage: "/compare <prompt>", Help: "compare the current and configured models side by side"},
	{Name: "collab", Usage: "/collab [register|list|delegate|done]", Help: "agent roles and delegation"},
	{Name: "msg", Usage: "/msg <session> <message>", Help: "send a message to another session"},
	{Name: "inbox", Usage: "/inbox", Help: "read peer messages for the active session"},
	{Name: "shared", Usage: "/shared [token-budget]", Help: "show shared cross-session project context"},
	{Name: "integrate", Usage: "/integrate [create|join|message|status|tasks|history]", Help: "multi-session integration group"},
	{Name: "worktrees", Usage: "/worktrees", Help: "session worktree dashboard"},
	{Name: "models", Usage: "/models", Help: "open the model manager"},
	{Name: "providers", Usage: "/providers", Help: "provider, model, and key health panel"},
	{Name: "keys", Usage: "/keys", Help: "stored credential names (values never shown)"},
	{Name: "sessions", Usage: "/sessions", Help: "list all sessions with aliases and status"},
	{Name: "session", Usage: "/session [new|switch|rename|close|status]", Help: "manage and switch sessions"},
	{Name: "resume", Usage: "/resume [id|last|search <text>|delete <id>]", Help: "list, search, resume, or delete sessions"},
	{Name: "export", Usage: "/export [md|json]", Help: "export the current session"},
	{Name: "stats", Usage: "/stats", Help: "show session metrics"},
	{Name: "permissions", Usage: "/permissions", Help: "show the permission policy"},
	{Name: "clear", Usage: "/clear", Help: "clear the conversation"},
	{Name: "compact", Usage: "/compact", Help: "trim old conversation history"},
	{Name: "quit", Usage: "/quit", Help: "exit NimCode", Aliases: []string{"exit", "q"}},
}

// Lookup resolves a name or alias.
func Lookup(name string) (Spec, bool) {
	name = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
	for _, s := range Specs {
		if s.Name == name {
			return s, true
		}
		for _, a := range s.Aliases {
			if a == name {
				return s, true
			}
		}
	}
	return Spec{}, false
}

// Names returns the primary command names.
func Names() []string {
	out := make([]string, 0, len(Specs))
	for _, s := range Specs {
		out = append(out, s.Name)
	}
	return out
}

// Suggest returns close command names for a typo, best first.
func Suggest(name string, max int) []string {
	name = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "/"))
	if max <= 0 {
		max = 3
	}
	type scored struct {
		name  string
		score int
	}
	var all []scored
	for _, n := range Names() {
		if strings.HasPrefix(n, name) {
			all = append(all, scored{n, 0})
			continue
		}
		d := levenshtein(name, n)
		if d <= 3 || strings.Contains(n, name) {
			all = append(all, scored{n, d})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].score == all[j].score {
			return all[i].name < all[j].name
		}
		return all[i].score < all[j].score
	})
	if len(all) > max {
		all = all[:max]
	}
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = s.name
	}
	return out
}

func levenshtein(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(br)]
}

func min(nums ...int) int {
	m := nums[0]
	for _, n := range nums[1:] {
		if n < m {
			m = n
		}
	}
	return m
}
