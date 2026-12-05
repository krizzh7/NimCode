package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/logx"
	"github.com/nimcode/nimcode/internal/mcp"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/tools"
)

// mcpServer is one running MCP server process.
type mcpServer struct {
	name   string
	client *mcp.Client
	cmd    *exec.Cmd
}

func (s mcpServer) close() {
	_ = s.client.Close()
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	_ = s.cmd.Wait()
}

// stdio adapts a child process's pipes to io.ReadWriteCloser.
type stdio struct {
	r io.ReadCloser
	w io.WriteCloser
}

func (s stdio) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s stdio) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s stdio) Close() error {
	_ = s.w.Close()
	return s.r.Close()
}

// startMCPServers starts every configured MCP server, discovers its tools, and
// registers them with the executor. Failures are logged and skipped; they do
// not prevent NimCode from starting.
func (a *App) startMCPServers(ctx context.Context) {
	if a.Exec == nil || len(a.Cfg.MCP.Servers) == 0 {
		return
	}
	names := make([]string, 0, len(a.Cfg.MCP.Servers))
	for name := range a.Cfg.MCP.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sc := a.Cfg.MCP.Servers[name]
		if strings.TrimSpace(sc.Command) == "" {
			continue
		}
		cmd := exec.Command(sc.Command, sc.Args...)
		cmd.Env = os.Environ()
		for k, v := range sc.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		stdin, err := cmd.StdinPipe()
		if err != nil {
			logx.Warn("mcp: stdin", "server", name, "error", err)
			continue
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			logx.Warn("mcp: stdout", "server", name, "error", err)
			continue
		}
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			logx.Warn("mcp: start", "server", name, "error", err)
			continue
		}
		client := mcp.New(stdio{r: stdout, w: stdin})
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, ierr := client.Initialize(tctx)
		var listed []mcp.Tool
		if ierr == nil {
			listed, ierr = client.ListTools(tctx)
		}
		cancel()
		if ierr != nil {
			logx.Warn("mcp: handshake", "server", name, "error", ierr)
			_ = client.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			continue
		}
		for _, tl := range listed {
			def := provider.ToolDef{
				Name:        mcpToolName(name, tl.Name),
				Description: strings.TrimSpace(tl.Description + " [MCP server: " + name + "]"),
				Parameters:  tl.InputSchema,
			}
			cl, toolName := client, tl.Name
			a.Exec.Extra = append(a.Exec.Extra, tools.ExternalTool{
				Def:   def,
				Class: permissions.ClassExec,
				Run: func(ctx context.Context, args map[string]any) (tools.Result, error) {
					text, isErr, err := cl.CallTool(ctx, toolName, args)
					if err != nil {
						return tools.Result{}, err
					}
					if isErr {
						return tools.Result{Output: text}, fmt.Errorf("MCP tool %s reported an error", toolName)
					}
					return tools.Result{Output: text}, nil
				},
			})
		}
		a.mcpServers = append(a.mcpServers, mcpServer{name: name, client: client, cmd: cmd})
	}
}

// closeMCPServers stops every MCP child process.
func (a *App) closeMCPServers() {
	for _, srv := range a.mcpServers {
		srv.close()
	}
	a.mcpServers = nil
}

// mcpToolName makes a provider-safe name: server_tool, alphanumerics, _ and -.
func mcpToolName(server, tool string) string {
	raw := server + "_" + tool
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}
