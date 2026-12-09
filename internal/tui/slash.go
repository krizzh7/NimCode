package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/app"
	"github.com/nimcode/nimcode/internal/bench"
	"github.com/nimcode/nimcode/internal/commands"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/integration"
	"github.com/nimcode/nimcode/internal/memory"
	"github.com/nimcode/nimcode/internal/review"
	"github.com/nimcode/nimcode/internal/sessions"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/verify"
	"github.com/nimcode/nimcode/internal/version"
)

// reviewMsg carries a completed review back to the UI.
type reviewMsg struct {
	report review.Report
	err    error
}

// reviewCmd runs a review off the UI goroutine.
func reviewCmd(a *app.App) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		rep, err := a.Review(ctx, true)
		return reviewMsg{report: rep, err: err}
	}
}

// compareMsg carries a completed model comparison.
type compareMsg struct {
	results []app.CompareResult
	prompt  string
	err     error
}

// compareCmd runs the same prompt against several models off the UI
// goroutine. It is read-only and restores the main conversation afterwards.
func compareCmd(a *app.App, prompt string) tea.Cmd {
	return func() tea.Msg {
		models := a.ComparisonModels(3)
		if len(models) == 0 {
			return compareMsg{err: fmt.Errorf("no models configured")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		return compareMsg{results: a.Compare(ctx, prompt, models), prompt: prompt}
	}
}

// benchMsg carries a completed benchmark run.
type benchMsg struct {
	result bench.Result
	path   string
	err    error
}

func benchCmd(a *app.App, model bool) tea.Cmd {
	return func() tea.Msg {
		timeout := 3 * time.Minute
		if model {
			timeout = 20 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		res, err := a.RunBenchmark(ctx, model)
		if err != nil {
			return benchMsg{err: err}
		}
		p, serr := a.SaveBenchmark(res)
		return benchMsg{result: res, path: p, err: serr}
	}
}

// verifyMsg carries a completed verification back to the UI.
type verifyMsg struct {
	report *verify.Report
	err    error
}

// verifyCmd runs the test/repair engine off the UI goroutine. Repair tool
// calls still route through the approval bridge.
func verifyCmd(a *app.App, fix bool, task string, max int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		rep, err := a.Verify(ctx, fix, task, max, nil)
		return verifyMsg{report: rep, err: err}
	}
}

func versionString() string { return version.Version }

func commandNames() []string { return commands.Names() }

// suggestion is one autocomplete entry.
type suggestion struct {
	value       string
	description string
}

// refreshSuggestions recomputes command or argument suggestions from the
// central registry.
func (m *Model) refreshSuggestions() {
	m.suggestOpen = false
	m.suggestList = nil
	m.suggestIndex = 0
	val := m.input.Value()
	if !strings.HasPrefix(val, "/") || m.palette.open || m.panel != "" || m.view != "" {
		return
	}
	raw := strings.TrimPrefix(val, "/")
	fields := strings.SplitN(raw, " ", 2)
	name := strings.ToLower(fields[0])
	var list []suggestion
	if len(fields) == 1 {
		for _, spec := range commands.Specs {
			if name == "" || strings.HasPrefix(spec.Name, name) {
				list = append(list, suggestion{value: "/" + spec.Name, description: spec.Help})
			}
		}
		for _, spec := range commands.Specs {
			if name != "" && !strings.HasPrefix(spec.Name, name) && strings.Contains(spec.Name, name) {
				list = append(list, suggestion{value: "/" + spec.Name, description: spec.Help})
			}
		}
	} else if spec, ok := commands.Lookup(name); ok {
		prefix := strings.ToLower(strings.TrimSpace(fields[1]))
		for _, arg := range usageArgs(spec.Usage) {
			if prefix == "" || strings.HasPrefix(strings.ToLower(arg), prefix) {
				list = append(list, suggestion{value: arg, description: "argument for /" + spec.Name})
			}
		}
	}
	if len(list) > 8 {
		list = list[:8]
	}
	m.suggestList = list
	m.suggestOpen = len(list) > 0
}

// usageArgs extracts real alternatives from a usage string such as
// "/integrate [create|join]". Placeholders like <name> are ignored.
func usageArgs(usage string) []string {
	start := strings.Index(usage, "[")
	end := strings.Index(usage, "]")
	if start < 0 || end <= start {
		return nil
	}
	var out []string
	for _, part := range strings.Split(usage[start+1:end], "|") {
		part = strings.TrimSpace(part)
		if part == "" || strings.ContainsAny(part, "<>") {
			continue
		}
		out = append(out, part)
	}
	return out
}

func (m *Model) moveSuggestion(delta int) {
	if len(m.suggestList) == 0 {
		return
	}
	m.suggestIndex = (m.suggestIndex + delta + len(m.suggestList)) % len(m.suggestList)
}

// acceptSuggestion completes the selected entry.
func (m *Model) acceptSuggestion() {
	if !m.suggestOpen || m.suggestIndex >= len(m.suggestList) {
		return
	}
	chosen := m.suggestList[m.suggestIndex]
	if strings.HasPrefix(chosen.value, "/") {
		m.input.SetValue(chosen.value + " ")
	} else {
		fields := strings.SplitN(m.input.Value(), " ", 2)
		m.input.SetValue(fields[0] + " " + chosen.value + " ")
	}
	m.input.CursorEnd()
	m.refreshSuggestions()
}

// commandHint lists matching commands for the composer footer. It is derived
// from the same registry that executes commands.
func (m *Model) commandHint() string {
	raw := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.input.Value()), "/"))
	name := strings.ToLower(strings.SplitN(raw, " ", 2)[0])
	var matches []string
	for _, spec := range commands.Specs {
		if name == "" || strings.HasPrefix(spec.Name, name) {
			matches = append(matches, "/"+spec.Name)
			if len(matches) == 7 {
				break
			}
		}
	}
	if len(matches) == 0 {
		return "no matching command · tab completes · esc clears"
	}
	return strings.Join(matches, "  ") + "   · tab completes"
}

// looksLikeAPIKey reports whether text resembles a credential. It is a
// safety net, not a validator: known prefixes or a long mixed token qualify.
func looksLikeAPIKey(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \n\t") {
		return false
	}
	for _, prefix := range []string{"nvapi-", "sk-", "sk-ant-", "sk-or-", "gsk_", "AIza", "xai-"} {
		if strings.HasPrefix(s, prefix) && len(s) >= 20 {
			return true
		}
	}
	if len(s) >= 40 {
		var letters, digits bool
		for _, r := range s {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
				letters = true
			case r >= '0' && r <= '9':
				digits = true
			}
		}
		return letters && digits
	}
	return false
}

// tailArgs returns args without the first element, safely for empty input.
func tailArgs(args []string) []string {
	if len(args) < 2 {
		return nil
	}
	return args[1:]
}

func (m *Model) bg() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 15*time.Second)
}

// executeSlash runs a slash command. Commands are real operations; none are
// display-only stubs.
func (m *Model) executeSlash(raw string) tea.Cmd {
	cmd, ok := commands.Parse(raw)
	if !ok {
		m.errored("invalid command; try /help")
		return nil
	}
	switch cmd.Name {
	case "help":
		m.appendHelp()

	case "model":
		args := cmd.Args
		if len(args) > 0 && args[0] == "add" {
			if len(args) < 2 {
				m.toast("usage: /model add <name>")
				return nil
			}
			if err := m.app.RegisterModel(args[1]); err != nil {
				m.toast(err.Error())
			} else {
				m.toast("model registered: " + args[1])
			}
			return nil
		}
		// Reserved subcommands display only and can never be model names.
		if len(args) == 0 || (len(args) == 1 && (args[0] == "list" || args[0] == "show" || args[0] == "current")) {
			m.openModelPicker()
			return nil
		}
		force := false
		name := ""
		if args[0] == "--force" {
			force = true
			if len(args) < 2 {
				m.toast("usage: /model --force <name>")
				return nil
			}
			name = args[1]
		} else {
			name = args[0]
		}
		maxArgs := 1
		if force {
			maxArgs = 2
		}
		if len(args) > maxArgs {
			m.toast(fmt.Sprintf("Unknown option %q. Usage: /model [list|current|add <name>|--force <name>|<name>]", args[maxArgs]))
			return nil
		}
		ctx, cancel := m.bg()
		defer cancel()
		previous := m.app.Cfg.Model
		pkg, warn, err := m.app.SwitchModelValidated(ctx, name, force)
		if err != nil {
			m.toast(err.Error())
			return nil
		}
		if previous != name {
			m.lastGoodModel = previous
		}
		m.toast("model: " + name)
		if warn != "" {
			m.toast(warn)
		}
		if len(pkg.Summarized) > 0 || len(pkg.Excluded) > 0 {
			m.toast(fmt.Sprintf("context trimmed: %d/%d tokens", pkg.UsedTokens, pkg.Budget))
		}

	case "provider":
		if len(cmd.Args) == 0 {
			m.notice("provider: " + m.app.Cfg.Provider + "\nAvailable: nvidia, openai, openrouter, ollama, custom\nSwitch with /provider <name>")
			return nil
		}
		if err := m.app.SwitchProvider(cmd.Args[0]); err != nil {
			m.errored(err.Error())
		} else {
			m.notice(fmt.Sprintf("provider switched to %s (model %s)", m.app.Cfg.Provider, m.app.Cfg.Model))
		}

	case "theme":
		if len(cmd.Args) == 0 {
			var names []string
			for _, th := range Themes {
				names = append(names, th.Name)
			}
			m.notice("theme: " + m.theme.Name + "\nAvailable: " + strings.Join(names, ", "))
			return nil
		}
		if !m.setTheme(strings.ToLower(cmd.Args[0])) {
			m.errored("unknown theme " + cmd.Args[0] + "; use mocha, tokyo, or mono")
		} else {
			m.notice("theme: " + m.theme.Name)
		}

	case "agent", "plan", "ask", "review":
		modes := map[string]agent.Mode{"agent": agent.ModeAgent, "plan": agent.ModePlan, "ask": agent.ModeAsk, "review": agent.ModeReview}
		m.app.SetMode(modes[cmd.Name])
		m.toast("mode: " + modeLabel(modes[cmd.Name]))
		if cmd.Name == "review" {
			return reviewCmd(m.app)
		}

	case "context":
		if len(cmd.Args) > 0 && cmd.Args[0] == "status" {
			ctx, cancel := m.bg()
			defer cancel()
			snap := m.app.Metrics.Snapshot()
			var b strings.Builder
			fmt.Fprintf(&b, "context: %d/%d tokens\nsession: %s\n", snap.ContextTokens, snap.ContextBudget, m.app.CurrentSession())
			if cp, interrupted, err := m.app.RestoreContinuity(ctx); err == nil && cp != nil {
				fmt.Fprintf(&b, "checkpoint v%d  state=%s  interrupted=%v\nnext: %s\n", cp.Version, cp.TaskState, interrupted, cp.NextAction)
				if interrupted {
					b.WriteString("interrupted work detected: review it; destructive operations are never re-run automatically\n")
				}
			} else {
				b.WriteString("no checkpoint recorded yet\n")
			}
			if mem, err := m.app.CurrentSessionMemory(ctx); err == nil && mem != nil {
				fmt.Fprintf(&b, "session memory: %s\n", mem.CurrentTask)
			}
			m.notice(strings.TrimRight(b.String(), "\n"))
			return nil
		}
		if len(cmd.Args) > 0 && cmd.Args[0] == "explain" {
			m.notice(limitLines(m.app.ContextPreview(strings.Join(cmd.Args[1:], " ")), 300))
			return nil
		}
		m.notice(limitLines(m.app.ContextPreview(strings.Join(cmd.Args, " ")), 300))

	case "map":
		m.notice(m.app.MapText())

	case "deps":
		target := ""
		if len(cmd.Args) > 0 {
			target = cmd.Args[0]
		}
		m.notice(m.app.DependencyReport(target))

	case "diff":
		ctx, cancel := m.bg()
		defer cancel()
		d, err := m.app.GitDiff(ctx)
		if err != nil {
			m.errored(err.Error())
		} else if strings.TrimSpace(d) == "" {
			m.notice("no uncommitted changes")
		} else {
			m.notice(limitLines(d, 400))
		}

	case "git":
		return m.runGit(cmd.Args)

	case "commit":
		msg := strings.Join(cmd.Args, " ")
		if strings.TrimSpace(msg) == "" {
			m.errored("usage: /commit <message>")
			return nil
		}
		ctx, cancel := m.bg()
		defer cancel()
		sha, err := m.app.Commit(ctx, msg)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("committed " + sha)
			return m.gitInfoCmd()
		}

	case "checkpoint":
		m.runCheckpoint(cmd.Args)

	case "recover":
		m.runRecover()

	case "verify":
		if m.verifying {
			m.errored("a verification is already running")
			return nil
		}
		fix := false
		max := 2
		var taskParts []string
		for _, arg := range cmd.Args {
			switch {
			case arg == "fix":
				fix = true
			case strings.HasPrefix(arg, "max="):
				fmt.Sscanf(strings.TrimPrefix(arg, "max="), "%d", &max)
			default:
				taskParts = append(taskParts, arg)
			}
		}
		task := strings.Join(taskParts, " ")
		if task == "" {
			task = "verify the workspace"
		}
		m.verifying = true
		m.state = "verifying"
		m.activityAdd("verify: starting")
		return verifyCmd(m.app, fix, task, max)

	case "memory":
		return m.runMemory(cmd.Args)

	case "benchmark":
		sub := "history"
		if len(cmd.Args) > 0 {
			sub = cmd.Args[0]
		}
		switch sub {
		case "run", "model":
			if m.benchmarking {
				m.errored("a benchmark is already running")
				return nil
			}
			m.benchmarking = true
			m.state = "benchmarking"
			return benchCmd(m.app, sub == "model")
		case "history":
			list, err := m.app.BenchmarkHistory()
			if err != nil {
				m.errored(err.Error())
				return nil
			}
			if len(list) == 0 {
				m.notice("no benchmark results yet; run /benchmark run")
				return nil
			}
			var b strings.Builder
			for i, r := range list {
				if i >= 8 {
					break
				}
				fmt.Fprintf(&b, "%s  %-13s %-24s completion %.0f%%  pass %.0f%%\n",
					r.StartedAt.Local().Format("2006-01-02 15:04"), r.Suite, r.Model,
					r.Aggregate.CompletionRate*100, r.Aggregate.TestPassRate*100)
			}
			m.notice(strings.TrimRight(b.String(), "\n"))
		default:
			m.errored("usage: /benchmark [run|model|history]")
		}

	case "compare":
		prompt := strings.Join(cmd.Args, " ")
		if strings.TrimSpace(prompt) == "" {
			m.errored("usage: /compare <prompt>")
			return nil
		}
		if m.comparing || m.streaming {
			m.errored("a model run is already active")
			return nil
		}
		m.comparing = true
		m.state = "comparing"
		m.items = append(m.items, chatItem{kind: "user", text: "/compare " + prompt, at: time.Now()})
		m.renderItems()
		return compareCmd(m.app, prompt)

	case "team":
		task := strings.Join(cmd.Args, " ")
		if strings.TrimSpace(task) == "" {
			m.errored("usage: /team <task>")
			return nil
		}
		if m.streaming {
			m.errored("agent is already running")
			return nil
		}
		m.items = append(m.items, chatItem{kind: "user", text: "/team " + task, at: time.Now()})
		return m.startRun(func(ctx context.Context, em func(agent.Event)) error {
			return m.app.RunTeam(ctx, task, em)
		})

	case "projects":
		ctx, cancel := m.bg()
		defer cancel()
		list, err := m.app.Store.List(ctx, 10)
		if err != nil {
			m.errored(err.Error())
			return nil
		}
		var b strings.Builder
		b.WriteString("workspace: " + m.app.WS.Root + "\n")
		if len(list) == 0 {
			b.WriteString("no saved projects or sessions yet")
		}
		for _, sess := range list {
			fmt.Fprintf(&b, "  %s  %s  %s\n", sess.ID, sess.UpdatedAt.Local().Format("2006-01-02 15:04"), truncate(sess.Title, 40))
		}
		m.notice(strings.TrimRight(b.String(), "\n"))

	case "tools":
		names := m.app.Exec.Names()
		var b strings.Builder
		fmt.Fprintf(&b, "%d tools:\n", len(names))
		for _, n := range names {
			fmt.Fprintf(&b, "  %-22s %s\n", n, m.app.Exec.ClassOf(n))
		}
		m.notice(strings.TrimRight(b.String(), "\n"))

	case "run":
		if len(cmd.Args) == 0 {
			m.notice("usage: /run <shell command>\nExecutes through the permission engine; approval is required unless the policy allows it.")
			return nil
		}
		return m.runShell(strings.Join(cmd.Args, " "))

	case "about":
		m.notice(version.Info() + "\nworkspace: " + m.app.WS.Root +
			"\nprovider: " + m.app.Cfg.Provider + "  model: " + m.app.Cfg.Model +
			"\nlicense: Apache-2.0\nhttps://github.com/krizzh7/NimCode")

	case "skills":
		if m.app.Skills == nil || m.app.Skills.Count() == 0 {
			m.notice("no skills found\nAdd Markdown skills under .nimcode/skills/ or the data directory's skills/")
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d skills:\n", m.app.Skills.Count())
		for _, sk := range m.app.Skills.List() {
			fmt.Fprintf(&b, "  %-24s %s\n", sk.Name, truncate(sk.Description, 80))
		}
		b.WriteString("\nActivate with /skill <name> for the next request.")
		m.notice(strings.TrimRight(b.String(), "\n"))

	case "skill":
		if len(cmd.Args) == 0 {
			m.errored("usage: /skill <name|off>")
			return nil
		}
		if cmd.Args[0] == "off" {
			m.app.ClearSkill()
			m.notice("skill cleared")
			return nil
		}
		if err := m.app.ActivateSkill(cmd.Args[0]); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("skill active for the next message: " + cmd.Args[0])
		}

	case "init":
		p, err := m.app.InitProjectFile()
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("created " + p + "\nEdit it to give NimCode project-specific guidance.")
		}

	case "plugins":
		sub := "list"
		if len(cmd.Args) > 0 {
			sub = cmd.Args[0]
		}
		switch sub {
		case "list":
			if m.app.Plugins == nil || m.app.Plugins.Count() == 0 {
				m.notice("no plugins loaded\nEnable with plugins.enabled: true and add executables under .nimcode/plugins/")
				return nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%d plugins (tools are permission-gated):\n", m.app.Plugins.Count())
			for _, pl := range m.app.Plugins.List() {
				fmt.Fprintf(&b, "  %-24s %s\n", "plugin_"+pl.Name, pl.Description)
			}
			m.notice(strings.TrimRight(b.String(), "\n"))
		case "add":
			if len(cmd.Args) < 2 {
				m.errored("usage: /plugins add <path-to-executable>")
				return nil
			}
			dst, err := m.app.AddPlugin(cmd.Args[1])
			if err != nil {
				m.errored(err.Error())
			} else {
				note := "installed " + dst
				if !m.app.Cfg.Plugins.Enabled {
					note += "\nplugins are disabled; set plugins.enabled: true to load them"
				}
				m.notice(note)
			}
		case "remove":
			if len(cmd.Args) < 2 {
				m.errored("usage: /plugins remove <name>")
				return nil
			}
			if err := m.app.RemovePlugin(cmd.Args[1]); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("removed plugin " + cmd.Args[1])
			}
		case "reload":
			if err := m.app.ReloadPlugins(); err != nil {
				m.errored(err.Error())
			} else {
				m.notice(fmt.Sprintf("reloaded %d plugin(s)", m.app.Plugins.Count()))
			}
		default:
			m.errored("usage: /plugins [list|add <path>|remove <name>|reload]")
		}

	case "mcp":
		sub := "list"
		if len(cmd.Args) > 0 {
			sub = cmd.Args[0]
		}
		switch sub {
		case "list":
			names := m.app.MCPServers()
			if len(names) == 0 {
				m.notice("no MCP servers running\nAdd one with /mcp add <name> <command> [args...]")
			} else {
				m.notice("MCP servers:\n  " + strings.Join(names, "\n  "))
			}
		case "add":
			if len(cmd.Args) < 3 {
				m.errored("usage: /mcp add <name> <command> [args...]")
				return nil
			}
			ctx, cancel := m.bg()
			defer cancel()
			if err := m.app.AddMCPServer(ctx, cmd.Args[1], cmd.Args[2], cmd.Args[3:], nil); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("MCP server " + cmd.Args[1] + " connected and saved")
			}
		case "auth":
			if len(cmd.Args) < 2 {
				m.errored("usage: /mcp auth <name>")
				return nil
			}
			name := cmd.Args[1]
			ch := make(chan tea.Msg, 4)
			m.authCh = ch
			a := m.app
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				err := a.AuthorizeMCPServer(ctx, name, func(u string) { ch <- mcpAuthURLMsg(u) })
				ch <- mcpAuthDoneMsg{name: name, err: err}
				close(ch)
			}()
			return waitAuthMsg(ch)

		case "remove":
			if len(cmd.Args) < 2 {
				m.errored("usage: /mcp remove <name>")
				return nil
			}
			if err := m.app.RemoveMCPServer(cmd.Args[1]); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("MCP server " + cmd.Args[1] + " removed")
			}
		default:
			m.errored("usage: /mcp [list|add <name> <command> [args...]|auth <name>|remove <name>]")
		}

	case "sessions":
		ctx, cancel := m.bg()
		defer cancel()
		list, err := m.app.Sessions(ctx)
		if err != nil {
			m.errored(err.Error())
			return nil
		}
		if len(list) == 0 {
			m.notice("no sessions")
			return nil
		}
		var b strings.Builder
		for _, sess := range list {
			mark := " "
			if m.app.Session != nil && sess.ID == m.app.Session.ID {
				mark = "*"
			}
			fmt.Fprintf(&b, "%s %-12s %-9s %-12s %s/%s  %s\n", mark, sess.Alias, sess.Status, sess.Role, sess.Provider, sess.Model, truncate(sess.Title, 30))
		}
		b.WriteString("\n/session switch <alias> · new · rename · close · status")
		m.notice(strings.TrimRight(b.String(), "\n"))

	case "session":
		sub := "status"
		if len(cmd.Args) > 0 {
			sub = cmd.Args[0]
		}
		ctx, cancel := m.bg()
		defer cancel()
		switch sub {
		case "new":
			sess, err := m.app.NewSession(ctx)
			if err != nil {
				m.errored(err.Error())
				return nil
			}
			m.items = nil
			m.assistantIdx = -1
			m.renderItems()
			m.notice("created " + sess.Alias + " (" + sess.ID + ")")

		case "fork":
			fork, msgs, err := m.app.ForkSession(ctx)
			if err != nil {
				m.errored(err.Error())
				return nil
			}
			m.loadMessages(msgs)
			m.notice("forked into " + fork.Alias + " (" + fork.ID + "); the original session is unchanged")

		case "switch":
			if len(cmd.Args) < 2 {
				m.errored("usage: /session switch <alias-or-id>")
				return nil
			}
			msgs, err := m.app.SwitchSession(ctx, cmd.Args[1])
			if err != nil {
				m.errored(err.Error())
				return nil
			}
			m.loadMessages(msgs)
			m.notice("switched to " + m.app.Session.Alias)

		case "rename":
			if len(cmd.Args) < 3 {
				m.errored("usage: /session rename <alias-or-id> <new-alias>")
				return nil
			}
			if err := m.app.RenameSession(ctx, cmd.Args[1], cmd.Args[2]); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("renamed to " + cmd.Args[2])
			}

		case "close":
			if len(cmd.Args) < 2 {
				m.errored("usage: /session close <alias-or-id>")
				return nil
			}
			if err := m.app.CloseSession(ctx, cmd.Args[1]); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("closed " + cmd.Args[1])
			}

		case "pause", "resume", "archive":
			if len(cmd.Args) < 2 {
				m.errored("usage: /session " + sub + " <alias-or-id>")
				return nil
			}
			status := map[string]string{"pause": "paused", "resume": "active", "archive": "archived"}[sub]
			if err := m.app.SetSessionStatus(ctx, cmd.Args[1], status); err != nil {
				m.errored(err.Error())
			} else {
				m.notice(cmd.Args[1] + " is now " + status)
			}

		case "status":
			m.notice(m.app.CurrentSession())

		default:
			m.errored("usage: /session [new|switch <x>|rename <x> <alias>|close <x>|status]")
		}

	case "integrate":
		if len(cmd.Args) > 0 && cmd.Args[0] == "schedule" {
			if m.scheduling {
				m.errored("a schedule is already running")
				return nil
			}
			max := 2
			if len(cmd.Args) > 1 {
				fmt.Sscanf(cmd.Args[1], "%d", &max)
			}
			m.scheduling = true
			m.state = "scheduling"
			m.activityAdd("schedule: starting")
			return scheduleCmd(m.app, max)
		}
		m.runIntegrate(cmd.Args)

	case "models":
		m.openModelPicker()

	case "providers":
		m.panel = "providers"

	case "keys":
		m.panel = "keys"

	case "worktrees":
		ctx, cancel := m.bg()
		defer cancel()
		list, err := m.app.ListWorktrees(ctx)
		m.worktreeSnap = list
		m.worktreeErr = ""
		if err != nil {
			m.worktreeErr = err.Error()
		}
		m.panel = "worktrees"

	case "collab":
		ctx, cancel := m.bg()
		defer cancel()
		sub := "list"
		if len(cmd.Args) > 0 {
			sub = cmd.Args[0]
		}
		rest := tailArgs(cmd.Args)
		switch sub {
		case "register":
			if len(rest) < 2 {
				m.errored("usage: /collab register <session> <role>")
			} else if err := m.app.RegisterCollabAgent(ctx, rest[0], rest[1]); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("registered " + rest[0] + " as " + rest[1])
			}
		case "list":
			agents, err := m.app.CollabAgents(ctx)
			if err != nil {
				m.errored(err.Error())
				return nil
			}
			if len(agents) == 0 {
				m.notice("no agents registered; use /collab register <session> <role>")
				return nil
			}
			var b strings.Builder
			for _, ag := range agents {
				fmt.Fprintf(&b, "  %-12s %-12s %-8s %s/%s\n", ag.Alias, ag.Role, ag.Status, ag.Provider, ag.Model)
			}
			m.notice(strings.TrimRight(b.String(), "\n"))
		case "delegate":
			if len(rest) < 2 {
				m.errored("usage: /collab delegate <session> <task title>")
			} else if task, err := m.app.DelegateCollabTask(ctx, rest[0], strings.Join(rest[1:], " ")); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("delegated " + task.ID + " to " + rest[0])
			}
		case "done":
			if len(rest) < 1 {
				m.errored("usage: /collab done <task-id> [report]")
			} else {
				report := ""
				if len(rest) > 1 {
					report = strings.Join(rest[1:], " ")
				}
				if err := m.app.CompleteCollabTask(ctx, rest[0], report); err != nil {
					m.errored(err.Error())
				} else {
					m.notice("completed " + rest[0])
				}
			}
		default:
			m.errored("usage: /collab [register <session> <role>|list|delegate <session> <title>|done <task>]")
		}

	case "runs":
		if len(m.runs) == 0 {
			m.notice("no runs recorded in this process")
			return nil
		}
		var b strings.Builder
		for _, r := range m.runs {
			fmt.Fprintf(&b, "  %s  %-10s %-18s %8s  in %d / out %d  tools %d  %s\n",
				r.Start.Format("15:04:05"), r.Session, truncate(r.Command, 18),
				r.Duration.Round(100*time.Millisecond), r.In, r.Out, r.Tools, r.Result)
		}
		m.notice(strings.TrimRight(b.String(), "\n"))

	case "resume":
		m.runResume(cmd.Args)

	case "export":
		format := "md"
		if len(cmd.Args) > 0 {
			format = strings.ToLower(cmd.Args[0])
		}
		if format != "md" && format != "markdown" && format != "json" {
			m.errored("usage: /export [md|json]")
			return nil
		}
		if format == "markdown" {
			format = "md"
		}
		ctx, cancel := m.bg()
		defer cancel()
		p, err := m.app.Export(ctx, format)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("exported to " + p)
		}

	case "stats":
		m.notice(m.app.Stats())

	case "permissions":
		m.notice(m.permissionsText())

	case "clear":
		m.confirm = &confirmState{
			question: "Clear the conversation and start a new session?",
			action: func() tea.Cmd {
				if err := m.app.Reset(context.Background()); err != nil {
					m.errored(err.Error())
					return nil
				}
				m.items = nil
				m.assistantIdx = -1
				m.usageIn, m.usageOut = 0, 0
				m.renderItems()
				m.notice("conversation cleared")
				return nil
			},
		}

	case "compact":
		n := m.app.Agent.Compact(12)
		if n == 0 {
			m.notice("nothing to compact")
		} else {
			m.notice(fmt.Sprintf("compacted %d older messages", n))
		}

	case "quit", "exit", "q":
		return tea.Quit

	default:
		sugg := commands.Suggest(cmd.Name, 3)
		msg := "unknown command /" + cmd.Name
		if len(sugg) > 0 {
			msg += "; did you mean /" + strings.Join(sugg, " or /") + "?"
		}
		m.errored(msg)
	}
	return nil
}

func (m *Model) runGit(args []string) tea.Cmd {
	ctx, cancel := m.bg()
	defer cancel()
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	rest := tailArgs(args)
	switch sub {
	case "status":
		m.notice(m.app.GitStatusText(ctx))
	case "log":
		n := 10
		if len(rest) > 0 {
			fmt.Sscanf(rest[0], "%d", &n)
		}
		out, err := m.app.GitLog(ctx, n)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(out)
		}
	case "branch":
		m.notice("branch: " + m.app.GitBranch(ctx))
	case "branches":
		if m.app.Git == nil {
			m.errored("not a git repository")
			return nil
		}
		list, err := m.app.Git.ListBranches(ctx)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(strings.Join(list, "\n"))
		}
	case "stage":
		if err := m.app.GitStage(ctx, rest...); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("staged changes")
		}
		return m.gitInfoCmd()
	case "unstage":
		if err := m.app.GitUnstage(ctx, rest...); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("unstaged changes")
		}
		return m.gitInfoCmd()
	case "switch":
		if len(rest) < 1 {
			m.errored("usage: /git switch <branch>")
			return nil
		}
		if err := m.app.GitSwitch(ctx, rest[0]); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("switched to " + rest[0])
		}
		return m.gitInfoCmd()
	case "create":
		if len(rest) < 1 {
			m.errored("usage: /git create <branch>")
			return nil
		}
		if err := m.app.GitCreateBranch(ctx, rest[0]); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("created and switched to " + rest[0])
		}
		return m.gitInfoCmd()
	default:
		m.errored("usage: /git [status|log|branch|branches|stage|unstage|switch|create]")
	}
	return nil
}

func (m *Model) runCheckpoint(args []string) {
	ctx, cancel := m.bg()
	defer cancel()
	sub := "create"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "create":
		id, err := m.app.Checkpoint(ctx)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("checkpoint created: " + id + "\nrestore with /checkpoint restore " + id)
		}
	case "list":
		ids, err := m.app.Checkpoints(ctx)
		if err != nil {
			m.errored(err.Error())
		} else if len(ids) == 0 {
			m.notice("no checkpoints")
		} else {
			m.notice("checkpoints:\n  " + strings.Join(ids, "\n  "))
		}
	case "restore":
		if len(args) < 2 {
			m.errored("usage: /checkpoint restore <id>")
			return
		}
		id := args[1]
		m.confirm = &confirmState{
			question: "Restore checkpoint " + id + "? This discards uncommitted tracked changes.",
			action: func() tea.Cmd {
				ctx, cancel := m.bg()
				defer cancel()
				if err := m.app.RestoreCheckpoint(ctx, id); err != nil {
					m.errored(err.Error())
				} else {
					m.notice("restored checkpoint " + id)
				}
				return m.gitInfoCmd()
			},
		}
	default:
		m.errored("usage: /checkpoint [create|list|restore <id>]")
	}
}

func (m *Model) runRecover() {
	plan := m.app.RecoveryPlan()
	if plan == nil {
		m.notice("no failed task to recover")
		return
	}
	m.notice(plan.Summary())
	if len(plan.Restorable) == 0 {
		m.notice("nothing can be restored safely")
		return
	}
	m.confirm = &confirmState{
		question: fmt.Sprintf("Restore %d file(s) from task %s? Files changed since the task are kept.", len(plan.Restorable), plan.TaskID),
		action: func() tea.Cmd {
			ctx, cancel := m.bg()
			defer cancel()
			recovered, conflicts, err := m.app.RecoverLast(ctx)
			if err != nil {
				m.errored(err.Error())
			} else {
				m.notice(fmt.Sprintf("recovered %d file(s)", len(recovered)))
				if len(conflicts) > 0 {
					m.notice("kept conflicting files: " + strings.Join(conflicts, ", "))
				}
			}
			return refreshIndexCmd(m.app)
		},
	}
}

type runResultMsg struct{ outcome tools.Outcome }

// runShell executes one shell command as a background command so approval
// prompts remain interactive while it runs.
func (m *Model) runShell(command string) tea.Cmd {
	exec := m.app.Exec
	args, _ := json.Marshal(map[string]string{"command": command})
	return func() tea.Msg {
		return runResultMsg{outcome: exec.Execute(context.Background(), tools.Call{ID: "dashboard-run", Name: "run_bash", Arguments: string(args)})}
	}
}

// showModelInfo prints the current model and available choices.
func (m *Model) runMemory(args []string) tea.Cmd {
	if m.app.Memory == nil {
		m.errored("project memory is unavailable")
		return nil
	}
	ctx, cancel := m.bg()
	defer cancel()
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	rest := tailArgs(args)
	switch sub {
	case "list":
		entries, err := m.app.Memory.List(ctx, memory.Filter{Limit: 30})
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(formatMemories(entries))
		}
	case "add":
		if len(rest) < 2 {
			m.errored("usage: /memory add <kind> <text>")
			return nil
		}
		kind := memory.Kind(strings.ToLower(rest[0]))
		if !memory.ValidKind(kind) {
			m.errored("invalid kind; use decision, convention, dependency, instruction, task_summary, or issue")
			return nil
		}
		content := strings.Join(rest[1:], " ")
		e, err := m.app.Memory.Add(ctx, memory.Entry{
			Kind: kind, Content: content, Provenance: "user", Source: "tui",
			Confidence: 0.9, Status: memory.StatusConfirmed,
		})
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("stored " + e.ID + " (" + string(kind) + ")")
		}
	case "search":
		if len(rest) == 0 {
			m.errored("usage: /memory search <text>")
			return nil
		}
		entries, err := m.app.Memory.Search(ctx, strings.Join(rest, " "), 20)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(formatMemories(entries))
		}
	case "confirm", "reject", "delete":
		if len(rest) == 0 {
			m.errored("usage: /memory " + sub + " <id>")
			return nil
		}
		var err error
		switch sub {
		case "confirm":
			err = m.app.Memory.Confirm(ctx, rest[0])
		case "reject":
			err = m.app.Memory.Reject(ctx, rest[0])
		case "delete":
			err = m.app.Memory.Delete(ctx, rest[0])
		}
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(sub + "ed " + rest[0])
		}
	case "correct":
		if len(rest) < 2 {
			m.errored("usage: /memory correct <id> <text>")
			return nil
		}
		if err := m.app.Memory.Correct(ctx, rest[0], strings.Join(rest[1:], " "), 0.95); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("corrected " + rest[0])
		}
	case "view":
		m.openContinuityView()
	case "checkpoint":
		cp, err := m.app.SaveManualCheckpoint(ctx)
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(fmt.Sprintf("checkpoint v%d saved (%s)", cp.Version, cp.ID))
		}
	case "history":
		list, err := m.app.ContinuityHistory(ctx, 20)
		if err != nil {
			m.errored(err.Error())
			return nil
		}
		if len(list) == 0 {
			m.notice("no checkpoints")
			return nil
		}
		var b strings.Builder
		for _, cp := range list {
			fmt.Fprintf(&b, "  v%-3d %-10s %-22s %s\n", cp.Version, cp.TaskState, cp.CreatedAt.Local().Format("2006-01-02 15:04"), truncate(cp.NextAction, 50))
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "restore":
		cp, interrupted, err := m.app.RestoreContinuity(ctx)
		if err != nil {
			m.errored(err.Error())
			return nil
		}
		if cp == nil {
			m.notice("no checkpoint to restore")
			return nil
		}
		m.notice(fmt.Sprintf("latest checkpoint v%d\nstate: %s\ninterrupted: %v\nnext action: %s\n(review before acting; nothing is re-run automatically)", cp.Version, cp.TaskState, interrupted, cp.NextAction))
	case "show":
		cp, _, err := m.app.RestoreContinuity(ctx)
		if err != nil || cp == nil {
			m.notice("no checkpoint")
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "checkpoint v%d  %s  trust=%s\nobjective: %s\nstate: %s\nnext: %s\n", cp.Version, cp.ID, cp.Trust, cp.Objective, cp.TaskState, cp.NextAction)
		for _, x := range []struct {
			name string
			vals []string
		}{{"completed", cp.Completed}, {"remaining", cp.Remaining}, {"decisions", cp.Decisions}, {"files", cp.FileChanges}, {"errors", cp.Errors}, {"approvals", cp.OutstandingApprovals}} {
			if len(x.vals) > 0 {
				fmt.Fprintf(&b, "%s:\n  %s\n", x.name, strings.Join(x.vals, "\n  "))
			}
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "status":
		snap := m.app.Metrics.Snapshot()
		var b strings.Builder
		fmt.Fprintf(&b, "session: %s\ncontext: %d/%d tokens\n", m.app.CurrentSession(), snap.ContextTokens, snap.ContextBudget)
		if cp, interrupted, err := m.app.RestoreContinuity(ctx); err == nil && cp != nil {
			fmt.Fprintf(&b, "checkpoint v%d  state=%s  interrupted=%v\nnext: %s\n", cp.Version, cp.TaskState, interrupted, cp.NextAction)
		}
		if mem, err := m.app.CurrentSessionMemory(ctx); err == nil && mem != nil {
			fmt.Fprintf(&b, "memory: %s\n", mem.CurrentTask)
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "context", "project":
		text, err := m.app.Memory.ContextText(ctx, 2000)
		if err != nil {
			m.errored(err.Error())
		} else if text == "" {
			m.notice("no confirmed project memory yet")
		} else {
			m.notice(text)
		}
	default:
		m.errored("usage: /memory [list|add <kind> <text>|search <q>|confirm <id>|reject <id>|correct <id> <text>|delete <id>|context]")
	}
	return m.memoryCountsCmd()
}

func formatMemories(list []memory.Entry) string {
	if len(list) == 0 {
		return "no memory entries"
	}
	var b strings.Builder
	for _, e := range list {
		mark := " "
		switch e.Status {
		case memory.StatusConfirmed:
			mark = "✓"
		case memory.StatusProposed:
			mark = "?"
		case memory.StatusRejected:
			mark = "✗"
		}
		fmt.Fprintf(&b, "%s %s [%s %s %.2f] %s\n   from %s · %s\n",
			mark, e.ID, e.Kind, e.Status, e.Confidence, truncate(e.Content, 160),
			e.Provenance, e.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) runResume(args []string) {
	ctx, cancel := m.bg()
	defer cancel()
	if len(args) == 0 {
		list, err := m.app.Store.List(ctx, 15)
		if err != nil {
			m.errored(err.Error())
			return
		}
		m.showSessions(list)
		return
	}
	switch args[0] {
	case "search":
		query := strings.Join(args[1:], " ")
		if strings.TrimSpace(query) == "" {
			m.errored("usage: /resume search <text>")
			return
		}
		list, err := m.app.Store.Search(ctx, query, 15)
		if err != nil {
			m.errored(err.Error())
			return
		}
		if len(list) == 0 {
			m.notice("no sessions matched " + query)
			return
		}
		m.showSessions(list)
		return
	case "delete":
		if len(args) < 2 {
			m.errored("usage: /resume delete <id>")
			return
		}
		id := args[1]
		m.confirm = &confirmState{
			question: "Delete session " + id + " permanently?",
			action: func() tea.Cmd {
				ctx, cancel := m.bg()
				defer cancel()
				if err := m.app.Store.Delete(ctx, id); err != nil {
					m.errored(err.Error())
				} else {
					m.notice("deleted session " + id)
				}
				return nil
			},
		}
		return
	}
	id := args[0]
	if id == "last" {
		list, err := m.app.Store.List(ctx, 1)
		if err != nil || len(list) == 0 {
			m.errored("no saved sessions")
			return
		}
		id = list[0].ID
	}
	msgs, err := m.app.Resume(ctx, id)
	if err != nil {
		m.errored(err.Error())
		return
	}
	m.loadMessages(msgs)
	m.notice(fmt.Sprintf("resumed session %s (%d messages)", id, len(msgs)))
}

func (m *Model) showSessions(list []sessions.Session) {
	if len(list) == 0 {
		m.notice("no saved sessions")
		return
	}
	var b strings.Builder
	b.WriteString("saved sessions (resume with /resume <id>, delete with /resume delete <id>):\n")
	for _, s := range list {
		title := s.Title
		if title == "" {
			title = "(untitled)"
		}
		fmt.Fprintf(&b, "  %s  %s  %-20s %s\n", s.ID, s.UpdatedAt.Local().Format("2006-01-02 15:04"), s.Model, truncate(title, 40))
	}
	m.notice(strings.TrimRight(b.String(), "\n"))
}

func (m *Model) loadMessages(msgs []conv.Message) {
	m.items = nil
	for _, msg := range msgs {
		switch msg.Role {
		case conv.RoleUser:
			m.items = append(m.items, chatItem{kind: "user", text: msg.Content, at: msg.CreatedAt})
		case conv.RoleAssistant:
			if strings.TrimSpace(msg.Content) != "" {
				m.items = append(m.items, chatItem{kind: "assistant", text: msg.Content, at: msg.CreatedAt})
			}
		case conv.RoleTool:
			state := "ok"
			switch {
			case strings.HasPrefix(msg.Content, "DENIED"):
				state = "denied"
			case strings.HasPrefix(msg.Content, "ERROR"):
				state = "failed"
			}
			c := tools.Call{ID: msg.ToolCallID, Name: msg.Name}
			o := tools.Outcome{Call: c, Result: tools.Result{Output: msg.Content}}
			m.items = append(m.items, chatItem{kind: "tool", call: &c, outcome: &o, state: state, at: msg.CreatedAt})
		}
	}
	m.assistantIdx = -1
	m.renderItems()
	m.vp.GotoBottom()
}

func (m *Model) permissionsText() string {
	grants := m.app.Perm.SessionKeys()
	g := "none"
	if len(grants) > 0 {
		g = strings.Join(grants, ", ")
	}
	return fmt.Sprintf(`mode:                 %s
auto-approve:         %s
trust workspace reads: %s
auto may run destructive: %s
session grants:       %s

Rules:
  reads                 allowed
  writes/edits          ask (auto-approve can allow)
  shell commands        ask (auto-approve can allow non-destructive)
  destructive commands  always ask explicitly
  git commits           ask (auto-approve can allow)
  checkpoint restore    always ask explicitly`,
		modeLabel(m.app.Agent.GetMode()), onOff(m.app.Perm.Auto()),
		onOff(m.app.Cfg.Permissions.TrustReads), onOff(m.app.Cfg.Permissions.AllowDestructive), g)
}

func (m *Model) appendHelp() {
	var b strings.Builder
	b.WriteString("Commands\n")
	for _, s := range commands.Specs {
		fmt.Fprintf(&b, "  %-28s %s\n", s.Usage, s.Help)
	}
	b.WriteString(`
Keys
  enter            send
  ctrl+j           newline
  ctrl+p           command palette
  ctrl+b           toggle sidebar
  shift+tab        cycle agent / plan / ask / review
  alt+n            new session
  alt+s            session switcher
  ctrl+o           expand/collapse tool cards
  ctrl+g           select the next tool card (diff navigation)
  tab              complete command / toggle focus
  pgup/pgdn        scroll conversation
  j/k              scroll when the conversation is focused
  ctrl+c           cancel the running agent, or quit
  ctrl+d           quit (empty input)
  esc              close overlay / clear status

Modes
  agent   autonomous: inspect, edit, execute, verify
  plan    read-only planning; produces a plan for approval
  ask     read-only questions
  review  read-only review of current changes

Permissions
  Writes, shell commands, and Git writes ask before running unless
  auto-approval is enabled. Destructive operations always ask.
  In Docker mode shell commands run in a disposable container that mounts
  only the workspace; otherwise they run on the host, unsandboxed.`)
	m.notice(b.String())
}

type mcpAuthURLMsg string

type mcpAuthDoneMsg struct {
	name string
	err  error
}

func waitAuthMsg(ch chan tea.Msg) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return mcpAuthDoneMsg{}
		}
		return msg
	}
}

// runIntegrate implements multi-session integration commands.
func (m *Model) runIntegrate(args []string) {
	ctx, cancel := m.bg()
	defer cancel()
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	rest := tailArgs(args)
	switch sub {
	case "create":
		if len(rest) < 1 {
			m.errored("usage: /integrate create <name>")
			return
		}
		g, err := m.app.CreateIntegrationGroup(ctx, rest[0])
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("created integration group " + g.Name + " (" + g.ID + ")")
		}
	case "use":
		if len(rest) < 1 {
			m.errored("usage: /integrate use <group>")
			return
		}
		g, err := m.app.UseIntegrationGroup(ctx, rest[0])
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice("using integration group " + g.Name)
		}
	case "view":
		m.openIntegrationView()
	case "groups":
		groups, err := m.app.IntegrationGroups(ctx)
		if err != nil {
			m.errored(err.Error())
			return
		}
		if len(groups) == 0 {
			m.notice("no integration groups")
			return
		}
		var b strings.Builder
		for _, g := range groups {
			fmt.Fprintf(&b, "  %-20s %-10s %s\n", g.Name, g.Status, g.ID)
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "join", "invite":
		if len(rest) < 1 {
			m.errored("usage: /integrate " + sub + " <session>")
			return
		}
		if err := m.app.JoinIntegrationSession(ctx, rest[0]); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("joined " + rest[0] + " to the integration group")
		}
	case "leave":
		if err := m.app.LeaveIntegrationSession(ctx); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("left the integration group")
		}
	case "message":
		if len(rest) < 2 {
			m.errored("usage: /integrate message <session> <message>")
			return
		}
		if _, err := m.app.SendIntegrationMessage(ctx, rest[0], "direct", strings.Join(rest[1:], " ")); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("message sent to " + rest[0])
		}
	case "broadcast":
		if len(rest) < 1 {
			m.errored("usage: /integrate broadcast <message>")
			return
		}
		if _, err := m.app.SendIntegrationMessage(ctx, "", "broadcast", strings.Join(rest, " ")); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("broadcast sent")
		}
	case "status":
		g, err := m.app.CurrentIntegrationGroup(ctx)
		if err != nil {
			m.errored(err.Error())
			return
		}
		members, _ := m.app.IntegrationMembers(ctx)
		var b strings.Builder
		fmt.Fprintf(&b, "group: %s (%s)  status: %s\n", g.Name, g.ID, g.Status)
		fmt.Fprintf(&b, "workspace: %s\n", g.Workspace)
		fmt.Fprintf(&b, "active session: %s\n", m.app.CurrentSession())
		b.WriteString("members:\n")
		for _, mem := range members {
			fmt.Fprintf(&b, "  %-12s %-10s %s\n", mem.Alias, mem.Role, mem.SessionID)
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "tasks":
		tasks, err := m.app.IntegrationTasks(ctx)
		if err != nil {
			m.errored(err.Error())
			return
		}
		if len(tasks) == 0 {
			m.notice("no tasks")
			return
		}
		var b strings.Builder
		for _, task := range tasks {
			fmt.Fprintf(&b, "  %-8s %-10s p%-3d %s\n", task.ID, task.Status, task.Priority, task.Title)
			if task.Report != "" {
				b.WriteString("           report: " + truncate(task.Report, 80) + "\n")
			}
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "task":
		if len(rest) < 1 {
			m.errored("usage: /integrate task add <title> | next | done <id> [report]")
			return
		}
		switch rest[0] {
		case "add":
			if len(rest) < 2 {
				m.errored("usage: /integrate task add <title>")
				return
			}
			task, err := m.app.AddIntegrationTask(ctx, strings.Join(rest[1:], " "), "")
			if err != nil {
				m.errored(err.Error())
			} else {
				m.notice("created task " + task.ID + ": " + task.Title)
			}
		case "next":
			task, err := m.app.NextIntegrationTask(ctx)
			if err != nil {
				m.errored(err.Error())
			} else if task == nil {
				m.notice("no ready tasks")
			} else {
				m.notice(fmt.Sprintf("%s p%d %s\n%s", task.ID, task.Priority, task.Title, task.Description))
			}
		case "done":
			if len(rest) < 2 {
				m.errored("usage: /integrate task done <id> [report]")
				return
			}
			report := ""
			if len(rest) > 2 {
				report = strings.Join(rest[2:], " ")
			}
			if err := m.app.SetIntegrationTaskStatus(ctx, rest[1], "Completed", report); err != nil {
				m.errored(err.Error())
			} else {
				m.notice("completed " + rest[1])
			}
		default:
			m.errored("usage: /integrate task add <title> | next | done <id> [report]")
		}
	case "pause", "resume":
		status := "paused"
		if sub == "resume" {
			status = "active"
		}
		if err := m.app.SetIntegrationGroupStatus(ctx, status); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("integration " + status)
		}
	case "disconnect":
		if err := m.app.SetIntegrationGroupStatus(ctx, "closed"); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("integration group disconnected")
		}
	case "plans":
		g, err := m.app.CurrentIntegrationGroup(ctx)
		if err != nil {
			m.errored(err.Error())
			return
		}
		plans, err := m.app.Integration.Plans(ctx, g.ID)
		if err != nil {
			m.errored(err.Error())
			return
		}
		if len(plans) == 0 {
			m.notice("no integration plans")
			return
		}
		var b strings.Builder
		for _, plan := range plans {
			approved := "-"
			if plan.Approval != nil {
				approved = fmt.Sprintf("v%d", plan.Approval.PlanVersion)
			}
			fmt.Fprintf(&b, "  %s  %-22s v%-3d %d change(s) %d conflict(s) approval=%s\n", plan.ID, plan.Status, plan.Version, len(plan.Changes), len(plan.Conflicts), approved)
		}
		m.notice(strings.TrimRight(b.String(), "\n"))

	case "history":
		msgs, err := m.app.IntegrationMessages(ctx, 50)
		if err != nil {
			m.errored(err.Error())
			return
		}
		if len(msgs) == 0 {
			m.notice("no messages")
			return
		}
		var b strings.Builder
		for _, msg := range msgs {
			to := msg.To
			if to == "" {
				to = "all"
			}
			fmt.Fprintf(&b, "  %s → %s [%s] %s\n", msg.From, to, msg.Kind, truncate(msg.Content, 100))
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "reserve":
		if len(rest) < 1 {
			m.errored("usage: /integrate reserve <path>")
			return
		}
		r, err := m.app.ReserveIntegrationFile(ctx, rest[0])
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(fmt.Sprintf("reserved %s until %s", r.Path, r.ExpiresAt.Local().Format("15:04:05")))
		}
	case "release":
		if len(rest) < 1 {
			m.errored("usage: /integrate release <path>")
			return
		}
		if err := m.app.ReleaseIntegrationFile(ctx, rest[0]); err != nil {
			m.errored(err.Error())
		} else {
			m.notice("released " + rest[0])
		}
	case "files":
		res, err := m.app.IntegrationReservations(ctx)
		if err != nil {
			m.errored(err.Error())
			return
		}
		acts, _ := m.app.IntegrationActivity(ctx, 20)
		var b strings.Builder
		b.WriteString("reservations:\n")
		if len(res) == 0 {
			b.WriteString("  none\n")
		}
		for _, r := range res {
			fmt.Fprintf(&b, "  %-32s %-12s expires %s\n", r.Path, r.SessionID, r.ExpiresAt.Local().Format("15:04:05"))
		}
		b.WriteString("activity:\n")
		if len(acts) == 0 {
			b.WriteString("  none\n")
		}
		for _, act := range acts {
			fmt.Fprintf(&b, "  %s %-12s %-10s %s\n", act.CreatedAt.Local().Format("15:04:05"), act.SessionID, act.Action, act.Path)
		}
		m.notice(strings.TrimRight(b.String(), "\n"))
	case "approve":
		if len(rest) < 1 {
			m.errored("usage: /integrate approve <plan-id>")
			return
		}
		plan, err := m.app.ApproveIntegrationPlan(ctx, rest[0])
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(fmt.Sprintf("approved plan %s version %d", plan.ID, plan.Version))
		}
	case "apply":
		if len(rest) < 1 {
			m.errored("usage: /integrate apply <plan-id>")
			return
		}
		plan, err := m.app.ApplyIntegrationPlan(ctx, rest[0])
		if err != nil {
			m.errored(err.Error())
		} else {
			m.notice(fmt.Sprintf("plan %s is %s", plan.ID, plan.Status))
		}
	default:
		// A session reference: /integrate <session> [--mode context|shared|worktree]
		target := sub
		mode := "context"
		for i := 0; i < len(rest); i++ {
			if rest[i] == "--mode" && i+1 < len(rest) {
				mode = rest[i+1]
			}
		}
		summary, err := m.app.IntegrateSession(ctx, target, mode)
		if err != nil {
			m.errored(err.Error())
			if summary != "" {
				m.notice(summary)
			}
		} else {
			m.notice(summary)
		}
	}
}

type scheduleMsg struct {
	res integration.ScheduleResult
	err error
}

func scheduleCmd(a *app.App, max int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		res, err := a.ScheduleIntegrationTasks(ctx, max, 20)
		return scheduleMsg{res: res, err: err}
	}
}
