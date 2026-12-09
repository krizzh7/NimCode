// Package cli implements the NimCode command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/app"
	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/credentials"
	"github.com/nimcode/nimcode/internal/gitx"
	"github.com/nimcode/nimcode/internal/logx"
	"github.com/nimcode/nimcode/internal/memory"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/review"
	"github.com/nimcode/nimcode/internal/sessions"
	"github.com/nimcode/nimcode/internal/tui"
	"github.com/nimcode/nimcode/internal/update"
	"github.com/nimcode/nimcode/internal/version"
	"github.com/nimcode/nimcode/internal/worktrees"
	"github.com/spf13/cobra"
)

type flags struct {
	config     string
	workspace  string
	model      string
	baseURL    string
	apiKeyEnv  string
	provider   string
	autoApprov bool
	docker     bool
	theme      string
	logLevel   string
	maxSteps   int
	dumpFrame  bool
	dumpSize   string
}

var fl flags

// Execute runs the CLI and returns a process exit code.
func Execute() int {
	root := newRoot()
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "nimcode:", err)
		return 1
	}
	return 0
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "nimcode",
		Short:         "AI coding agent for the terminal",
		Long:          "NimCode is a terminal AI development environment.\nIntelligence. Engineering. Inside your terminal.",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected arguments %q; use 'nimcode run <prompt>' for headless mode", args)
			}
			return runTUI(cmd)
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&fl.config, "config", "", "configuration file (default ~/.config/nimcode/config.yaml)")
	pf.StringVar(&fl.workspace, "workspace", "", "workspace directory")
	pf.StringVar(&fl.model, "model", "", "model name")
	pf.StringVar(&fl.baseURL, "base-url", "", "OpenAI-compatible API base URL")
	pf.StringVar(&fl.apiKeyEnv, "api-key-env", "", "environment variable holding the API key")
	pf.StringVar(&fl.provider, "provider", "", "provider preset: nvidia, openai, openrouter, ollama, custom")
	pf.BoolVar(&fl.autoApprov, "auto-approve", false, "auto-approve non-destructive tool calls")
	pf.BoolVar(&fl.docker, "docker", false, "run shell commands in a Docker container")
	pf.StringVar(&fl.theme, "theme", "", "theme: mocha, tokyo, mono")
	pf.StringVar(&fl.logLevel, "log-level", "", "log level: debug, info, warn, error")
	pf.IntVar(&fl.maxSteps, "max-steps", 0, "maximum agent steps per task")
	pf.BoolVar(&fl.dumpFrame, "dump-frame", false, "render one TUI frame to stdout and exit (debug)")
	pf.StringVar(&fl.dumpSize, "size", "120x35", "frame size for --dump-frame, e.g. 80x24")

	root.AddCommand(newRun(), newTeam(), newReviewCmd(), newVerifyCmd(), newMemoryCmd(), newBenchmarkCmd(), newCompareCmd(), newDepsCmd(), newProviderCmd(), newKeysCmd(), newWorktreeCmd(), newUpdateCmd(), newInit(), newConfigCmd(), newDoctor(), newSessions(), newVersion())
	return root
}

func newVersion() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprintln(cmd.OutOrStdout(), version.Info())
		},
	}
}

func newRun() *cobra.Command {
	return &cobra.Command{
		Use:   "run [prompt]",
		Short: "Run one agent task without the TUI",
		Long:  "Run one agent task headlessly. Reads the prompt from stdin when no argument is given.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHeadless(cmd, args)
		},
	}
}

func newTeam() *cobra.Command {
	return &cobra.Command{
		Use:   "team [task]",
		Short: "Run the specialist agent pipeline",
		Long:  "Run the sequential specialist pipeline: architect, developer, reviewer, testing, security.",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTeam(cmd, args)
		},
	}
}

func runTeam(cmd *cobra.Command, args []string) error {
	task := strings.Join(args, " ")
	if strings.TrimSpace(task) == "" {
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return err
		}
		task = strings.TrimSpace(string(data))
	}
	if task == "" {
		return errors.New("no task; pass an argument or stdin")
	}
	cfg, err := resolveConfig(cmd)
	if err != nil {
		return err
	}
	setupLogging(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
	defer stop()

	a, err := app.New(ctx, cfg, permissions.PolicyApprover{Auto: cfg.AutoApprove})
	if err != nil {
		return err
	}
	defer a.Close()

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	err = a.RunTeam(ctx, task, func(ev agent.Event) {
		switch ev.Kind {
		case agent.EventText:
			fmt.Fprint(out, ev.Text)
		case agent.EventNotice:
			fmt.Fprintln(errOut, ev.Text)
		case agent.EventToolStart:
			if ev.Call != nil {
				fmt.Fprintf(errOut, "  → %s\n", ev.Call.Name)
			}
		case agent.EventToolEnd:
			if ev.Outcome != nil {
				status := "ok"
				if ev.Outcome.Err != nil {
					status = ev.Outcome.Err.Error()
				}
				fmt.Fprintf(errOut, "  ← %s %s\n", ev.Outcome.Call.Name, status)
			}
		case agent.EventError:
			if ev.Err != nil {
				fmt.Fprintln(errOut, "error:", ev.Err)
			}
		case agent.EventDone:
			fmt.Fprintln(out)
		}
	})
	return err
}

func newReviewCmd() *cobra.Command {
	var noModel bool
	cmd := &cobra.Command{
		Use:   "review",
		Short: "Review uncommitted changes",
		Long:  "Analyze the current uncommitted diff with deterministic rules and, when reviewer_model is configured, a validated model review.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			setupLogging(cfg)
			a, err := app.New(context.Background(), cfg, permissions.PolicyApprover{Auto: false})
			if err != nil {
				return err
			}
			defer a.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			rep, rerr := a.Review(ctx, !noModel)
			if rep.Files > 0 || len(rep.Findings) > 0 {
				fmt.Fprintln(cmd.OutOrStdout(), rep.Render())
			}
			if rerr != nil {
				return rerr
			}
			if n := rep.CountAtLeast(review.High); n > 0 {
				return fmt.Errorf("review found %d high-severity finding(s)", n)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&noModel, "no-model", false, "deterministic rules only")
	return cmd
}

func newVerifyCmd() *cobra.Command {
	var fix bool
	var maxIter int
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Run the project's tests and optionally repair failures",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			setupLogging(cfg)
			ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
			defer stop()
			a, err := app.New(ctx, cfg, permissions.PolicyApprover{Auto: cfg.AutoApprove})
			if err != nil {
				return err
			}
			defer a.Close()
			task := strings.Join(args, " ")
			if task == "" {
				task = "verify the workspace"
			}
			rep, err := a.Verify(ctx, fix, task, maxIter, func(ev agent.Event) {
				if ev.Kind == agent.EventText {
					fmt.Fprint(cmd.OutOrStdout(), ev.Text)
				} else if ev.Kind == agent.EventNotice {
					fmt.Fprintln(cmd.ErrOrStderr(), ev.Text)
				}
			})
			if rep != nil {
				fmt.Fprintln(cmd.OutOrStdout(), rep.Render())
			}
			if err != nil {
				return err
			}
			if rep == nil || !rep.Success {
				return errors.New("verification failed")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&fix, "fix", false, "attempt bounded automatic repair of failures")
	cmd.Flags().IntVar(&maxIter, "max-iterations", 2, "maximum repair iterations (1-5)")
	return cmd
}

func newMemoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "memory",
		Short: "Inspect and manage persistent project memory",
	}
	withStore := func(fn func(cmd *cobra.Command, st *memory.Store) error) func(*cobra.Command, []string) error {
		return func(c *cobra.Command, args []string) error {
			cfg, err := resolveConfig(c)
			if err != nil {
				return err
			}
			st, err := memory.Open(filepath.Join(cfg.DataDir(), "memory.db"))
			if err != nil {
				return err
			}
			defer st.Close()
			return fn(c, st)
		}
	}
	list := &cobra.Command{Use: "list", Short: "List memory entries", RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		entries, err := st.List(context.Background(), memory.Filter{Limit: 50})
		if err != nil {
			return err
		}
		printMemories(c, entries)
		return nil
	})}
	add := &cobra.Command{Use: "add <kind> <text>", Short: "Add a confirmed memory", Args: cobra.MinimumNArgs(2), RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		kind := memory.Kind(strings.ToLower(c.Flags().Arg(0)))
		if !memory.ValidKind(kind) {
			return fmt.Errorf("invalid kind %q", kind)
		}
		text := strings.Join(c.Flags().Args()[1:], " ")
		e, err := st.Add(context.Background(), memory.Entry{Kind: kind, Content: text, Provenance: "user", Source: "cli", Confidence: 0.9, Status: memory.StatusConfirmed})
		if err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), "stored", e.ID)
		return nil
	})}
	search := &cobra.Command{Use: "search <query>", Short: "Search memory", Args: cobra.ExactArgs(1), RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		entries, err := st.Search(context.Background(), c.Flags().Arg(0), 30)
		if err != nil {
			return err
		}
		printMemories(c, entries)
		return nil
	})}
	confirm := &cobra.Command{Use: "confirm <id>", Short: "Trust a proposed memory", Args: cobra.ExactArgs(1), RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		if err := st.Confirm(context.Background(), c.Flags().Arg(0)); err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), "confirmed", c.Flags().Arg(0))
		return nil
	})}
	reject := &cobra.Command{Use: "reject <id>", Short: "Reject a memory", Args: cobra.ExactArgs(1), RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		if err := st.Reject(context.Background(), c.Flags().Arg(0)); err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), "rejected", c.Flags().Arg(0))
		return nil
	})}
	del := &cobra.Command{Use: "delete <id>", Short: "Delete a memory", Args: cobra.ExactArgs(1), RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		if err := st.Delete(context.Background(), c.Flags().Arg(0)); err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), "deleted", c.Flags().Arg(0))
		return nil
	})}
	correct := &cobra.Command{Use: "correct <id> <text>", Short: "Correct a memory and confirm it", Args: cobra.MinimumNArgs(2), RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		args := c.Flags().Args()
		if err := st.Correct(context.Background(), args[0], strings.Join(args[1:], " "), 0.95); err != nil {
			return err
		}
		fmt.Fprintln(c.OutOrStdout(), "corrected", args[0])
		return nil
	})}
	contextCmd := &cobra.Command{Use: "context", Short: "Print the memory injected into prompts", RunE: withStore(func(c *cobra.Command, st *memory.Store) error {
		text, err := st.ContextText(context.Background(), 2000)
		if err != nil {
			return err
		}
		if text == "" {
			fmt.Fprintln(c.OutOrStdout(), "no confirmed project memory")
			return nil
		}
		fmt.Fprint(c.OutOrStdout(), text)
		return nil
	})}
	cmd.AddCommand(list, add, search, confirm, reject, del, correct, contextCmd)
	return cmd
}

func printMemories(c *cobra.Command, entries []memory.Entry) {
	if len(entries) == 0 {
		fmt.Fprintln(c.OutOrStdout(), "no memory entries")
		return
	}
	for _, e := range entries {
		fmt.Fprintf(c.OutOrStdout(), "%s [%s %s %.2f] %s\n  from %s · %s\n",
			e.ID, e.Kind, e.Status, e.Confidence, e.Content, e.Provenance, e.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
}

func newBenchmarkCmd() *cobra.Command {
	var modelSuite bool
	var noSave bool
	cmd := &cobra.Command{
		Use:   "benchmark",
		Short: "Run repeatable benchmark suites",
		Long:  "Run the deterministic engine benchmark, or the real-model suite with --model. Results are persisted.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			setupLogging(cfg)
			ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
			defer stop()
			a, err := app.New(ctx, cfg, permissions.PolicyApprover{Auto: true})
			if err != nil {
				return err
			}
			defer a.Close()
			runCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
			defer cancel()
			res, err := a.RunBenchmark(runCtx, modelSuite)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), res.Render())
			if !noSave {
				p, err := a.SaveBenchmark(res)
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "saved:", p)
			}
			if res.Aggregate.CompletionRate < 1 {
				return errors.New("benchmark tasks did not all complete")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&modelSuite, "model", false, "run the real-model suite (requires an API key)")
	cmd.Flags().BoolVar(&noSave, "no-save", false, "do not persist the result")
	return cmd
}

func newCompareCmd() *cobra.Command {
	var models string
	cmd := &cobra.Command{
		Use:   "compare <prompt>",
		Short: "Compare models on the same prompt",
		Long:  "Ask the same prompt of several models with tools disabled and show each answer with latency and token usage.",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			setupLogging(cfg)
			ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
			defer stop()
			a, err := app.New(ctx, cfg, permissions.PolicyApprover{Auto: false})
			if err != nil {
				return err
			}
			defer a.Close()
			var list []string
			if strings.TrimSpace(models) != "" {
				for _, m := range strings.Split(models, ",") {
					if m = strings.TrimSpace(m); m != "" {
						list = append(list, m)
					}
				}
			} else {
				list = a.ComparisonModels(3)
			}
			results := a.Compare(ctx, strings.Join(args, " "), list)
			if len(results) == 0 {
				return errors.New("no models to compare")
			}
			for _, r := range results {
				fmt.Fprintf(cmd.OutOrStdout(), "\n=== %s ===\n", r.Model)
				if r.Err != nil {
					fmt.Fprintf(cmd.OutOrStdout(), "FAILED: %v\n", r.Err)
					continue
				}
				fmt.Fprintln(cmd.OutOrStdout(), strings.TrimRight(r.Text, "\n"))
				fmt.Fprintf(cmd.OutOrStdout(), "(%s, ttft %s, %d in / %d out)\n",
					r.Duration.Round(time.Millisecond), r.TTFT.Round(time.Millisecond), r.TokensIn, r.TokensOut)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&models, "models", "", "comma-separated model list (default: current plus configured)")
	return cmd
}

func newDepsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "deps [file]",
		Short: "Show dependency graph, impact, and related tests",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			a, err := app.New(context.Background(), cfg, permissions.PolicyApprover{Auto: false})
			if err != nil {
				return err
			}
			defer a.Close()
			target := ""
			if len(args) > 0 {
				target = args[0]
			}
			fmt.Fprintln(cmd.OutOrStdout(), a.DependencyReport(target))
			return nil
		},
	}
}

func newProviderCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "provider", Short: "Inspect and test model providers"}
	list := &cobra.Command{
		Use: "list", Short: "List provider presets",
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := resolveConfig(c)
			if err != nil {
				return err
			}
			names := make([]string, 0, len(config.Presets))
			for n := range config.Presets {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				mark := " "
				if n == cfg.Provider {
					mark = "*"
				}
				preset := config.Presets[n]
				fmt.Fprintf(c.OutOrStdout(), "%s %-12s %-38s key=%s\n", mark, n, preset.BaseURL, orNone(preset.KeyEnv))
			}
			return nil
		},
	}
	models := &cobra.Command{
		Use: "models", Short: "List configured models",
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := resolveConfig(c)
			if err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "active: %s (%s)\n", cfg.Model, cfg.Provider)
			for _, m := range cfg.Models {
				fmt.Fprintf(c.OutOrStdout(), "  %s\n", m)
			}
			return nil
		},
	}
	test := &cobra.Command{
		Use: "test [provider]", Short: "Check endpoint reachability and key presence",
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := resolveConfig(c)
			if err != nil {
				return err
			}
			name := cfg.Provider
			if len(args) > 0 {
				name = strings.ToLower(args[0])
			}
			preset, ok := config.Presets[name]
			if !ok {
				return fmt.Errorf("unknown provider preset %q", name)
			}
			key := os.Getenv(preset.KeyEnv)
			if preset.KeyEnv != "" && key == "" {
				return fmt.Errorf("%s is not set", preset.KeyEnv)
			}
			ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(preset.BaseURL, "/")+"/models", nil)
			if err != nil {
				return err
			}
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
			if err != nil {
				return fmt.Errorf("cannot reach %s: %w", preset.BaseURL, err)
			}
			defer resp.Body.Close()
			io.CopyN(io.Discard, resp.Body, 1<<20)
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return fmt.Errorf("%s rejected the credential (HTTP %d)", name, resp.StatusCode)
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return fmt.Errorf("%s returned HTTP %d", name, resp.StatusCode)
			}
			fmt.Fprintf(c.OutOrStdout(), "%s: endpoint reachable and credential accepted\n", name)
			return nil
		},
	}
	cmd.AddCommand(list, models, test)
	return cmd
}

func newKeysCmd() *cobra.Command {
	openVault := func(c *cobra.Command) (*credentials.Vault, *config.Config, error) {
		cfg, err := resolveConfig(c)
		if err != nil {
			return nil, nil, err
		}
		v, err := credentials.Open(filepath.Join(cfg.DataDir(), "credentials.json"), filepath.Join(cfg.DataDir(), "credentials.key"))
		return v, cfg, err
	}
	cmd := &cobra.Command{Use: "keys", Short: "Manage stored API credentials (values are never printed)"}
	list := &cobra.Command{
		Use: "list", Short: "List credential names",
		RunE: func(c *cobra.Command, args []string) error {
			v, _, err := openVault(c)
			if err != nil {
				return err
			}
			names := v.Names()
			if len(names) == 0 {
				fmt.Fprintln(c.OutOrStdout(), "no stored credentials")
				return nil
			}
			for _, n := range names {
				fmt.Fprintln(c.OutOrStdout(), n)
			}
			return nil
		},
	}
	add := &cobra.Command{
		Use: "add <name>", Short: "Store a credential read from stdin",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			data, err := io.ReadAll(io.LimitReader(c.InOrStdin(), 64<<10))
			if err != nil {
				return err
			}
			secret := strings.TrimSpace(string(data))
			if secret == "" {
				return fmt.Errorf("no credential on stdin; pipe it, e.g. printf %%s \"$KEY\" | nimcode keys add nvidia.primary")
			}
			v, _, err := openVault(c)
			if err != nil {
				return err
			}
			if err := v.Put(args[0], secret); err != nil {
				return err
			}
			fmt.Fprintln(c.OutOrStdout(), "stored", args[0])
			return nil
		},
	}
	remove := &cobra.Command{
		Use: "remove <name>", Short: "Delete a stored credential",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			v, _, err := openVault(c)
			if err != nil {
				return err
			}
			if err := v.Delete(args[0]); err != nil {
				return err
			}
			fmt.Fprintln(c.OutOrStdout(), "removed", args[0])
			return nil
		},
	}
	cmd.AddCommand(list, add, remove)
	return cmd
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func newWorktreeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "worktree", Short: "Manage isolated session worktrees"}
	manager := func(c *cobra.Command) (*worktrees.Manager, error) {
		cfg, err := resolveConfig(c)
		if err != nil {
			return nil, err
		}
		return worktrees.New(cfg.Workspace, filepath.Join(cfg.DataDir(), "worktrees"))
	}
	list := &cobra.Command{
		Use: "list", Short: "List managed worktrees",
		RunE: func(c *cobra.Command, args []string) error {
			m, err := manager(c)
			if err != nil {
				return err
			}
			items, err := m.List(context.Background())
			if err != nil {
				return err
			}
			if len(items) == 0 {
				fmt.Fprintln(c.OutOrStdout(), "no managed worktrees")
				return nil
			}
			for _, wt := range items {
				fmt.Fprintf(c.OutOrStdout(), "%-16s %-28s %s\n", wt.SessionID, wt.Branch, wt.Path)
			}
			return nil
		},
	}
	create := &cobra.Command{
		Use: "create <session> [base]", Short: "Create an isolated worktree",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(c *cobra.Command, args []string) error {
			m, err := manager(c)
			if err != nil {
				return err
			}
			base := "HEAD"
			if len(args) > 1 {
				base = args[1]
			}
			wt, err := m.Create(context.Background(), args[0], base)
			if err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "created %s on %s at %s\n", wt.SessionID, wt.Branch, wt.Path)
			return nil
		},
	}
	status := &cobra.Command{
		Use: "status <session>", Short: "Show changes and commits",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			m, err := manager(c)
			if err != nil {
				return err
			}
			ctx := context.Background()
			dirty, files, err := m.Status(ctx, args[0])
			if err != nil {
				return err
			}
			commits, _ := m.Commits(ctx, args[0], 5)
			fmt.Fprintf(c.OutOrStdout(), "dirty: %v (%d file(s))\n", dirty, len(files))
			for _, f := range files {
				fmt.Fprintln(c.OutOrStdout(), "  "+f)
			}
			if commits != "" {
				fmt.Fprintln(c.OutOrStdout(), "recent commits:\n"+commits)
			}
			return nil
		},
	}
	var force bool
	remove := &cobra.Command{
		Use: "remove <session>", Short: "Remove a worktree (branch is kept)",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			m, err := manager(c)
			if err != nil {
				return err
			}
			if err := m.Remove(context.Background(), args[0], force); err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "removed worktree for %s\n", args[0])
			return nil
		},
	}
	remove.Flags().BoolVar(&force, "force", false, "remove even with uncommitted changes (explicit approval)")
	stale := &cobra.Command{
		Use: "stale", Short: "List unregistered worktree directories (never deleted)",
		RunE: func(c *cobra.Command, args []string) error {
			m, err := manager(c)
			if err != nil {
				return err
			}
			items, err := m.Stale(context.Background())
			if err != nil {
				return err
			}
			for _, p := range items {
				fmt.Fprintln(c.OutOrStdout(), p)
			}
			return nil
		},
	}
	cmd.AddCommand(list, create, status, remove, stale)
	return cmd
}

func newUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use: "update", Short: "Check for a newer NimCode release",
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := resolveConfig(c)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
			defer stop()
			ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			info, err := update.CheckCached(ctx, nil, update.DefaultAPI, version.Version, update.DefaultCachePath(cfg.DataDir()), time.Hour)
			if err != nil {
				return fmt.Errorf("could not check for updates: %w", err)
			}
			out := c.OutOrStdout()
			fmt.Fprintf(out, "current: %s\n", version.Version)
			if info.Latest == "" {
				fmt.Fprintln(out, "no published release was found")
				return nil
			}
			fmt.Fprintf(out, "latest:  %s\n", info.Latest)
			if !info.Newer {
				fmt.Fprintln(out, "NimCode is up to date")
				return nil
			}
			fmt.Fprintf(out, "\nUpdate available: %s\n%s\n\n", info.Latest, info.URL)
			fmt.Fprintln(out, "Update with the installer once the release is published:")
			fmt.Fprintf(out, "  curl -fsSL https://raw.githubusercontent.com/krizzh7/NimCode/master/scripts/install.sh | sh -s -- --version %s --force\n", info.Latest)
			fmt.Fprintln(out, "or rebuild from source: git pull && go build -trimpath -o nimcode ./cmd/nimcode")
			return nil
		},
	}
}

func newInit() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write a starter configuration file",
		RunE: func(cmd *cobra.Command, args []string) error {
			path := fl.config
			if path == "" {
				path = config.DefaultConfigPath()
			}
			if err := config.InitFile(path); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "wrote", config.Expand(path))
			return nil
		},
	}
}

func newConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "Print the resolved configuration (secrets are not shown)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			keyState := "missing"
			if cfg.HasAPIKey() {
				keyState = "set"
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "config file:   %s\n", cfg.ConfigPath)
			fmt.Fprintf(out, "provider:      %s\n", cfg.Provider)
			fmt.Fprintf(out, "model:         %s\n", cfg.Model)
			fmt.Fprintf(out, "base url:      %s\n", cfg.BaseURL)
			fmt.Fprintf(out, "api key env:   %s (%s)\n", cfg.APIKeyEnv, keyState)
			fmt.Fprintf(out, "workspace:     %s\n", cfg.Workspace)
			fmt.Fprintf(out, "theme:         %s\n", cfg.Theme)
			fmt.Fprintf(out, "sidebar:       %v\n", cfg.Sidebar)
			fmt.Fprintf(out, "auto approve:  %v\n", cfg.AutoApprove)
			fmt.Fprintf(out, "shell timeout: %s\n", cfg.ShellTimeout)
			fmt.Fprintf(out, "max steps:     %d\n", cfg.MaxSteps)
			fmt.Fprintf(out, "context budget: %d\n", cfg.ContextBudget)
			fmt.Fprintf(out, "docker:        %v (%s)\n", cfg.Docker.Enabled, cfg.Docker.Image)
			fmt.Fprintf(out, "log level:     %s\n", cfg.LogLevel)
			fmt.Fprintf(out, "data dir:      %s\n", cfg.DataDir())
			return nil
		},
	}
}

func newDoctor() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the environment for common problems",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			ok := true
			check := func(name string, pass bool, detail string) {
				mark := "ok  "
				if !pass {
					mark = "FAIL"
					ok = false
				}
				fmt.Fprintf(out, "[%s] %-18s %s\n", mark, name, detail)
			}
			_, wsErr := os.Stat(cfg.Workspace)
			check("workspace", wsErr == nil, cfg.Workspace)
			check("api key", cfg.HasAPIKey(), cfg.APIKeyEnv)
			_, inGit := gitx.Detect(cfg.Workspace)
			check("git", inGit, "repository detected")
			_, dockerErr := execLookPath("docker")
			check("docker", dockerErr == nil || !cfg.Docker.Enabled, map[bool]string{true: "docker available", false: "docker not found (required by --docker)"}[dockerErr == nil])
			dirErr := os.MkdirAll(cfg.DataDir(), 0o700)
			check("data dir", dirErr == nil, cfg.DataDir())
			if !ok {
				return errors.New("doctor found problems")
			}
			return nil
		},
	}
}

func newSessions() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "Inspect persisted sessions",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List recent sessions",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			st, err := sessions.Open(cfg.DBPath())
			if err != nil {
				return err
			}
			defer st.Close()
			list, err := st.List(context.Background(), 30)
			if err != nil {
				return err
			}
			if len(list) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no sessions")
				return nil
			}
			for _, s := range list {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %-24s %s\n", s.ID, s.UpdatedAt.Local().Format("2006-01-02 15:04"), s.Model, s.Title)
			}
			return nil
		},
	}
	show := &cobra.Command{
		Use:   "show <id>",
		Short: "Print a session as Markdown",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			st, err := sessions.Open(cfg.DBPath())
			if err != nil {
				return err
			}
			defer st.Close()
			md, err := st.ExportMarkdown(context.Background(), args[0])
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.OutOrStdout(), md)
			return nil
		},
	}
	del := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			st, err := sessions.Open(cfg.DBPath())
			if err != nil {
				return err
			}
			defer st.Close()
			if err := st.Delete(context.Background(), args[0]); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "deleted", args[0])
			return nil
		},
	}
	search := &cobra.Command{
		Use:   "search <query>",
		Short: "Search session titles and message content",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := resolveConfig(cmd)
			if err != nil {
				return err
			}
			st, err := sessions.Open(cfg.DBPath())
			if err != nil {
				return err
			}
			defer st.Close()
			list, err := st.Search(context.Background(), args[0], 30)
			if err != nil {
				return err
			}
			if len(list) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no matching sessions")
				return nil
			}
			for _, s := range list {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %-24s %s\n", s.ID, s.UpdatedAt.Local().Format("2006-01-02 15:04"), s.Model, s.Title)
			}
			return nil
		},
	}
	cmd.AddCommand(list, show, del, search)
	return cmd
}

func overrides(cmd *cobra.Command) config.Overrides {
	var o config.Overrides
	set := func(name string) bool { return cmd.Flags().Changed(name) }
	if set("config") {
		o.ConfigPath = &fl.config
	}
	if set("workspace") {
		o.Workspace = &fl.workspace
	}
	if set("model") {
		o.Model = &fl.model
	}
	if set("base-url") {
		o.BaseURL = &fl.baseURL
	}
	if set("api-key-env") {
		o.APIKeyEnv = &fl.apiKeyEnv
	}
	if set("provider") {
		o.Provider = &fl.provider
	}
	if set("auto-approve") {
		o.AutoApprove = &fl.autoApprov
	}
	if set("docker") {
		o.Docker = &fl.docker
	}
	if set("theme") {
		o.Theme = &fl.theme
	}
	if set("log-level") {
		o.LogLevel = &fl.logLevel
	}
	if set("max-steps") {
		o.MaxSteps = &fl.maxSteps
	}
	return o
}

func resolveConfig(cmd *cobra.Command) (*config.Config, error) {
	return config.Load(fl.config, overrides(cmd))
}

func setupLogging(cfg *config.Config) {
	if err := os.MkdirAll(cfg.DataDir(), 0o700); err != nil {
		return
	}
	_ = logx.Setup(cfg.LogPath(), cfg.LogLevel, false)
	if key, err := cfg.APIKey(); err == nil && key != "" {
		logx.SetSecrets(key)
	}
}

func runTUI(cmd *cobra.Command) error {
	cfg, err := resolveConfig(cmd)
	if err != nil {
		return err
	}
	setupLogging(cfg)
	approver := tui.NewApprover()
	a, err := app.New(context.Background(), cfg, approver)
	if err != nil {
		return err
	}
	defer a.Close()

	model := tui.New(a, approver)
	if fl.dumpFrame {
		width, height := 120, 35
		if fl.dumpSize != "" {
			if _, err := fmt.Sscanf(fl.dumpSize, "%dx%d", &width, &height); err != nil || width < 20 || height < 8 {
				return fmt.Errorf("invalid --size %q (want WxH, minimum 20x8)", fl.dumpSize)
			}
		}
		fmt.Fprint(cmd.OutOrStdout(), tui.RenderFrame(model, width, height))
		return nil
	}
	p := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err = p.Run()
	return err
}

func runHeadless(cmd *cobra.Command, args []string) error {
	prompt := strings.Join(args, " ")
	if strings.TrimSpace(prompt) == "" {
		data, err := io.ReadAll(cmd.InOrStdin())
		if err != nil {
			return err
		}
		prompt = strings.TrimSpace(string(data))
	}
	if prompt == "" {
		return errors.New("no prompt; pass an argument or stdin")
	}
	cfg, err := resolveConfig(cmd)
	if err != nil {
		return err
	}
	setupLogging(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
	defer stop()

	approver := permissions.PolicyApprover{Auto: cfg.AutoApprove}
	a, err := app.New(ctx, cfg, approver)
	if err != nil {
		return err
	}
	defer a.Close()

	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()
	err = a.Send(ctx, prompt, func(ev agent.Event) {
		switch ev.Kind {
		case agent.EventText:
			fmt.Fprint(out, ev.Text)
		case agent.EventNotice:
			fmt.Fprintln(errOut, "note:", ev.Text)
		case agent.EventToolStart:
			if ev.Call != nil {
				fmt.Fprintf(errOut, "→ %s\n", ev.Call.Name)
			}
		case agent.EventToolEnd:
			if ev.Outcome != nil {
				status := "ok"
				if ev.Outcome.Err != nil {
					status = ev.Outcome.Err.Error()
				}
				fmt.Fprintf(errOut, "← %s (%s) %s\n", ev.Outcome.Call.Name, ev.Outcome.Result.Duration.Round(1e6), status)
			}
		case agent.EventError:
			if ev.Err != nil {
				fmt.Fprintln(errOut, "error:", ev.Err)
			}
		case agent.EventDone:
			fmt.Fprintln(out)
		}
	})
	if err != nil {
		return err
	}
	return nil
}

// execLookPath is a small indirection so doctor stays testable.
var execLookPath = func(name string) (string, error) {
	for _, dir := range strings.Split(os.Getenv("PATH"), string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New(name + " not found in PATH")
}
