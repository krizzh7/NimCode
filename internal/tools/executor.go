// Package tools implements the agent's tool surface.
//
// Every tool has a strict JSON schema, is validated before execution, and is
// routed through the permission engine. Model output can never bypass
// validation or approval.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/gitx"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/sandbox"
	"github.com/nimcode/nimcode/internal/workspace"
)

// Call is one model-requested tool invocation.
type Call struct {
	ID        string
	Name      string
	Arguments string
}

// Result is the structured outcome of a tool.
type Result struct {
	Output    string
	Diff      string
	ExitCode  *int
	Duration  time.Duration
	Paths     []string
	Truncated bool
}

// Content renders the result for the model as a tool message.
func (r Result) Content() string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(r.Output, "\n"))
	if r.Diff != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("```diff\n")
		b.WriteString(strings.TrimRight(r.Diff, "\n"))
		b.WriteString("\n```")
	}
	if r.ExitCode != nil {
		fmt.Fprintf(&b, "\nexit code: %d", *r.ExitCode)
	}
	if r.Truncated {
		b.WriteString("\n[output truncated]")
	}
	return strings.TrimSpace(b.String())
}

// DeniedError reports a tool call rejected by the permission engine.
type DeniedError struct {
	Tool   string
	Reason string
}

func (e *DeniedError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("%s was denied by the permission policy", e.Tool)
	}
	return fmt.Sprintf("%s was denied: %s", e.Tool, e.Reason)
}

// Outcome pairs a call with its result or error.
type Outcome struct {
	Call   Call
	Result Result
	Err    error
}

// Executor runs tools for one session.
type Executor struct {
	WS            *workspace.Workspace
	Perm          *permissions.Engine
	Approver      permissions.Approver
	Shell         *sandbox.Runner
	Git           *gitx.Repo
	MaxOutput     int
	ToolTimeout   time.Duration
	Exclude       []string
	AllowGitWrite bool
	// Extra holds runtime-registered tools (MCP servers, plugins). They pass
	// through the same validation and permission engine as built-in tools.
	Extra []ExternalTool
}

// ExternalTool is a tool supplied at runtime.
type ExternalTool struct {
	Def   provider.ToolDef
	Class permissions.Class
	// Owner identifies the subsystem that registered the tool, e.g.
	// "mcp:<server>" or "plugin:<name>", so it can be removed at runtime.
	Owner string
	Run   func(ctx context.Context, args map[string]any) (Result, error)
}

func (e *Executor) extra(name string) (ExternalTool, bool) {
	for _, x := range e.Extra {
		if x.Def.Name == name {
			return x, true
		}
	}
	return ExternalTool{}, false
}

type handler func(ctx context.Context, e *Executor, args map[string]any) (Result, error)

type spec struct {
	name        string
	description string
	class       permissions.Class
	params      map[string]any
	run         handler
}

func (e *Executor) specs() map[string]spec {
	all := []spec{
		readFileSpec(), writeFileSpec(), editFileSpec(), listFilesSpec(), searchFilesSpec(),
		runBashSpec(), gitStatusSpec(), gitDiffSpec(), gitLogSpec(), gitBranchSpec(),
		gitCreateBranchSpec(), gitCommitSpec(), gitRestoreCheckpointSpec(),
	}
	m := make(map[string]spec, len(all))
	for _, s := range all {
		m[s.name] = s
	}
	return m
}

// Definitions returns the tool schemas advertised to the model.
func (e *Executor) Definitions() []provider.ToolDef {
	m := e.specs()
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]provider.ToolDef, 0, len(names)+len(e.Extra))
	for _, n := range names {
		s := m[n]
		out = append(out, provider.ToolDef{Name: s.name, Description: s.description, Parameters: s.params})
	}
	for _, x := range e.Extra {
		out = append(out, x.Def)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Names lists the registered tool names.
func (e *Executor) Names() []string {
	m := e.specs()
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ClassOf returns the permission class of a tool. Unknown tools are treated
// as the most restrictive class.
func (e *Executor) ClassOf(name string) permissions.Class {
	if s, ok := e.specs()[name]; ok {
		return s.class
	}
	if x, ok := e.extra(name); ok {
		return x.Class
	}
	return permissions.ClassDestructive
}

// Execute validates, authorizes, and runs one call.
func (e *Executor) Execute(ctx context.Context, c Call) Outcome {
	out := Outcome{Call: c}
	run := handler(nil)
	class := permissions.ClassDestructive
	params := map[string]any(nil)
	if s, ok := e.specs()[c.Name]; ok {
		run, class, params = s.run, s.class, s.params
	} else if x, ok := e.extra(c.Name); ok {
		run, class, params = func(ctx context.Context, _ *Executor, args map[string]any) (Result, error) {
			return x.Run(ctx, args)
		}, x.Class, x.Def.Parameters
	} else {
		out.Err = fmt.Errorf("unknown tool %q", c.Name)
		return out
	}
	args, err := parseArgs(c.Arguments)
	if err != nil {
		out.Err = fmt.Errorf("%s: malformed arguments: %w", c.Name, err)
		return out
	}
	if err := validate(params, args); err != nil {
		out.Err = fmt.Errorf("%s: invalid arguments: %w", c.Name, err)
		return out
	}
	req := permissions.Request{
		CallID:      c.ID,
		Tool:        c.Name,
		Class:       class,
		Paths:       pathsFromArgs(args),
		Environment: "workspace " + e.WS.Root,
	}
	switch c.Name {
	case "run_bash":
		cmd, _ := args["command"].(string)
		req.Command = cmd
		req.Summary = "run shell command"
		req.Destructive = permissions.IsDestructiveCommand(cmd)
		if req.Destructive {
			req.Class = permissions.ClassDestructive
			req.Consequences = "may delete or overwrite files or alter the host"
		}
		if e.Shell != nil {
			req.Environment = e.Shell.Environment()
		}
	case "git_restore_checkpoint":
		req.Destructive = true
		req.Summary = "restore working tree to checkpoint " + fmt.Sprint(args["checkpoint_id"])
		req.Consequences = "overwrites uncommitted changes in the working tree"
	case "git_commit":
		req.Summary = "stage all changes and commit"
	default:
		req.Summary = c.Name + " " + strings.Join(req.Paths, ", ")
	}

	choice, err := e.Perm.Decide(ctx, req, e.Approver)
	if err != nil {
		out.Err = &DeniedError{Tool: c.Name, Reason: err.Error()}
		return out
	}
	if !permissions.Allowed(choice) {
		out.Err = &DeniedError{Tool: c.Name, Reason: string(choice)}
		return out
	}

	runCtx := ctx
	if e.ToolTimeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, e.ToolTimeout)
		defer cancel()
	}
	start := time.Now()
	res, err := run(runCtx, e, args)
	res.Duration = time.Since(start)
	res.Paths = req.Paths
	if e.MaxOutput > 0 {
		res = clampResult(res, e.MaxOutput)
	}
	out.Result = res
	out.Err = err
	return out
}

func parseArgs(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("trailing data after JSON object")
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// validate enforces the schema: required fields, known fields, and types.
func validate(schema map[string]any, args map[string]any) error {
	props, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]any)
	for _, r := range required {
		name, _ := r.(string)
		if _, ok := args[name]; !ok {
			return fmt.Errorf("missing required field %q", name)
		}
	}
	for name, v := range args {
		def, ok := props[name].(map[string]any)
		if !ok {
			return fmt.Errorf("unknown field %q", name)
		}
		typ, _ := def["type"].(string)
		if err := checkType(name, typ, v); err != nil {
			return err
		}
		if enum, ok := def["enum"].([]any); ok {
			s, _ := v.(string)
			found := false
			for _, allowed := range enum {
				if a, _ := allowed.(string); a == s {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("field %q must be one of %v", name, enum)
			}
		}
	}
	return nil
}

func checkType(name, typ string, v any) error {
	switch typ {
	case "", "any":
		return nil
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("field %q must be a string", name)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("field %q must be a boolean", name)
		}
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return fmt.Errorf("field %q must be an integer", name)
		}
		if _, err := n.Int64(); err != nil {
			return fmt.Errorf("field %q must be an integer", name)
		}
	case "number":
		if _, ok := v.(json.Number); !ok {
			return fmt.Errorf("field %q must be a number", name)
		}
	case "array":
		if _, ok := v.([]any); !ok {
			return fmt.Errorf("field %q must be an array", name)
		}
	default:
		return fmt.Errorf("field %q has unsupported schema type %q", name, typ)
	}
	return nil
}

func pathsFromArgs(args map[string]any) []string {
	for _, key := range []string{"path"} {
		if s, ok := args[key].(string); ok && s != "" {
			return []string{s}
		}
	}
	return nil
}

func clampResult(r Result, max int) Result {
	if len(r.Output) > max {
		r.Output = r.Output[:max] + "\n[truncated]"
		r.Truncated = true
	}
	if len(r.Diff) > max {
		r.Diff = r.Diff[:max] + "\n[truncated]"
		r.Truncated = true
	}
	return r
}

func str(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

func optStr(args map[string]any, key string) (string, bool) {
	s, ok := args[key].(string)
	return s, ok && s != ""
}

func intArg(args map[string]any, key string, def int) int {
	n, ok := args[key].(json.Number)
	if !ok {
		return def
	}
	v, err := n.Int64()
	if err != nil {
		return def
	}
	return int(v)
}

func optInt(args map[string]any, key string) (int, bool) {
	n, ok := args[key].(json.Number)
	if !ok {
		return 0, false
	}
	v, err := n.Int64()
	if err != nil {
		return 0, false
	}
	return int(v), true
}

// stringProp is a small schema helper.
func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func objectSchema(props map[string]any, required ...string) map[string]any {
	req := make([]any, 0, len(required))
	for _, r := range required {
		req = append(req, r)
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             req,
		"additionalProperties": false,
	}
}
