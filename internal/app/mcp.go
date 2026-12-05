package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/logx"
	"github.com/nimcode/nimcode/internal/mcp"
	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/tools"
)

// persistedMCP is one entry in the runtime MCP registry.
type persistedMCP struct {
	Command  string            `json:"command,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	URL      string            `json:"url,omitempty"`
	TokenEnv string            `json:"token_env,omitempty"`
}

type mcpServer struct {
	name   string
	client *mcp.Client
	cmd    *exec.Cmd
}

func (s mcpServer) close() {
	_ = s.client.Close()
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
}

// stdio adapts a child process's pipes to io.ReadWriteCloser.
type stdio struct {
	r io.ReadCloser
	w io.WriteCloser
}

func (s stdio) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s stdio) Write(p []byte) (int, error) { return s.w.Write(p) }
func (s stdio) Close() error                { _ = s.w.Close(); return s.r.Close() }

func (a *App) mcpRegistryPath() string { return filepath.Join(a.Cfg.DataDir(), "mcp-servers.json") }

func (a *App) loadMCPRegistry() map[string]persistedMCP {
	reg := map[string]persistedMCP{}
	data, err := os.ReadFile(a.mcpRegistryPath())
	if err == nil {
		_ = json.Unmarshal(data, &reg)
	}
	return reg
}

func (a *App) saveMCPRegistry(reg map[string]persistedMCP) error {
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.mcpRegistryPath()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(a.mcpRegistryPath(), data, 0o600)
}

// startMCPServers merges configured and persisted servers and starts them.
func (a *App) startMCPServers(ctx context.Context) {
	if a.Exec == nil {
		return
	}
	reg := a.loadMCPRegistry()
	for name, sc := range a.Cfg.MCP.Servers {
		reg[name] = persistedMCP{Command: sc.Command, Args: sc.Args, Env: sc.Env, URL: sc.URL, TokenEnv: sc.TokenEnv}
	}
	if len(reg) == 0 {
		return
	}
	_ = a.saveMCPRegistry(reg)
	names := make([]string, 0, len(reg))
	for n := range reg {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		s := reg[name]
		if err := a.startMCPServer(ctx, name, s.Command, s.Args, s.Env, s.URL, s.TokenEnv); err != nil {
			logx.Warn("mcp: server unavailable", "server", name, "error", err)
		}
	}
}

// startMCPServer launches one server, discovers its tools, and registers them.
func (a *App) startMCPServer(ctx context.Context, name, command string, args []string, env map[string]string, serverURL, tokenEnv string) error {
	if strings.TrimSpace(command) == "" && strings.TrimSpace(serverURL) == "" {
		return fmt.Errorf("command or url is required")
	}
	for _, s := range a.mcpServers {
		if s.name == name {
			return fmt.Errorf("MCP server %q is already running", name)
		}
	}
	var (
		client *mcp.Client
		cmd    *exec.Cmd
		tr     *mcp.HTTPTransport
	)
	if strings.TrimSpace(serverURL) != "" {
		token := a.mcpToken(name).AccessToken
		if token == "" && tokenEnv != "" {
			token = os.Getenv(tokenEnv)
		}
		tr = &mcp.HTTPTransport{URL: serverURL, Token: token}
		client = mcp.New(tr)
	} else {
		cmd = exec.Command(command, args...)
		cmd.Env = os.Environ()
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			return err
		}
		client = mcp.New(stdio{r: stdout, w: stdin})
	}
	cleanup := func() {
		_ = client.Close()
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := client.Initialize(tctx); err != nil {
		cleanup()
		return err
	}
	listed, err := client.ListTools(tctx)
	if err != nil {
		cleanup()
		return err
	}
	for _, tl := range listed {
		def := provider.ToolDef{
			Name:        mcpToolName(name, tl.Name),
			Description: strings.TrimSpace(tl.Description + " [MCP server: " + name + "]"),
			Parameters:  tl.InputSchema,
		}
		cl, toolName := client, tl.Name
		a.Exec.Extra = append(a.Exec.Extra, tools.ExternalTool{
			Def: def, Class: permissions.ClassExec, Owner: "mcp:" + name,
			Run: func(ctx context.Context, args map[string]any) (tools.Result, error) {
				text, isErr, err := cl.CallTool(ctx, toolName, args)
				var he *mcp.HTTPError
				if errors.As(err, &he) && he.Status == http.StatusUnauthorized && tr != nil {
					if fresh, ok := a.refreshMCPToken(name); ok {
						tr.SetToken(fresh)
						text, isErr, err = cl.CallTool(ctx, toolName, args)
					}
				}
				if err != nil {
					if errors.As(err, &he) && he.Status == http.StatusUnauthorized {
						return tools.Result{}, fmt.Errorf("MCP authorization required for %q; run /mcp auth %s (%w)", name, name, err)
					}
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
	return nil
}

// AddMCPServer starts a server and persists it for future sessions.
func (a *App) AddMCPServer(ctx context.Context, name, command string, args []string, env map[string]string) error {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, " \t/\\") {
		return fmt.Errorf("invalid MCP server name %q", name)
	}
	if err := a.startMCPServer(ctx, name, command, args, env, "", ""); err != nil {
		return err
	}
	reg := a.loadMCPRegistry()
	reg[name] = persistedMCP{Command: command, Args: args, Env: env}
	return a.saveMCPRegistry(reg)
}

// RemoveMCPServer stops a server, unregisters its tools, and forgets it.
func (a *App) RemoveMCPServer(name string) error {
	found := false
	for i, s := range a.mcpServers {
		if s.name == name {
			s.close()
			a.mcpServers = append(a.mcpServers[:i], a.mcpServers[i+1:]...)
			found = true
			break
		}
	}
	owner := "mcp:" + name
	kept := a.Exec.Extra[:0]
	for _, x := range a.Exec.Extra {
		if x.Owner != owner {
			kept = append(kept, x)
		}
	}
	a.Exec.Extra = kept
	reg := a.loadMCPRegistry()
	delete(reg, name)
	if err := a.saveMCPRegistry(reg); err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("MCP server %q is not running", name)
	}
	return nil
}

// MCPServers lists running MCP server names.
func (a *App) MCPServers() []string {
	out := make([]string, 0, len(a.mcpServers))
	for _, s := range a.mcpServers {
		out = append(out, s.name)
	}
	sort.Strings(out)
	return out
}

func (a *App) closeMCPServers() {
	for _, srv := range a.mcpServers {
		srv.close()
	}
	a.mcpServers = nil
}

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

// mcpTokens opens the per-user MCP token store.
func (a *App) mcpTokens() (*mcp.TokenStore, error) {
	return mcp.OpenTokenStore(filepath.Join(a.Cfg.DataDir(), "mcp-tokens.json"))
}

// mcpToken returns a usable token, refreshing it when expired.
func (a *App) mcpToken(name string) mcp.Token {
	store, err := a.mcpTokens()
	if err != nil {
		return mcp.Token{}
	}
	tok, ok := store.Get(name)
	if !ok {
		return mcp.Token{}
	}
	if tok.AccessToken != "" && tok.Expired(time.Now()) && tok.RefreshToken != "" && tok.TokenEndpoint != "" {
		meta := &mcp.AuthServerMetadata{TokenEndpoint: tok.TokenEndpoint}
		if refreshed, rerr := mcp.Refresh(context.Background(), nil, meta, tok.ClientID, tok.RefreshToken, ""); rerr == nil {
			refreshed.TokenEndpoint = tok.TokenEndpoint
			refreshed.ClientID = tok.ClientID
			if refreshed.RefreshToken == "" {
				refreshed.RefreshToken = tok.RefreshToken
			}
			_ = store.Put(name, refreshed)
			return refreshed
		}
	}
	return tok
}

// AuthorizeMCPServer runs the OAuth flow for a registered HTTP MCP server and
// saves the token. onURL receives the authorization URL to open.
func (a *App) AuthorizeMCPServer(ctx context.Context, name string, onURL func(string)) error {
	reg := a.loadMCPRegistry()
	entry, ok := reg[name]
	if !ok || strings.TrimSpace(entry.URL) == "" {
		return fmt.Errorf("MCP server %q is not a registered HTTP server", name)
	}
	rm, err := mcp.DiscoverResource(ctx, nil, entry.URL)
	if err != nil {
		return fmt.Errorf("resource discovery: %w", err)
	}
	if len(rm.AuthorizationServers) == 0 {
		return fmt.Errorf("server advertises no authorization server")
	}
	meta, err := mcp.DiscoverAuthServer(ctx, nil, rm.AuthorizationServers[0])
	if err != nil {
		return fmt.Errorf("authorization discovery: %w", err)
	}
	tok, err := mcp.Authorize(ctx, meta, mcp.AuthorizeOptions{
		Scopes: rm.ScopesSupported, Resource: entry.URL, OnURL: onURL,
	})
	if err != nil {
		return err
	}
	store, err := a.mcpTokens()
	if err != nil {
		return err
	}
	return store.Put(name, tok)
}

// refreshMCPToken forces a token refresh after a 401. It reports whether a
// usable token was obtained.
func (a *App) refreshMCPToken(name string) (string, bool) {
	store, err := a.mcpTokens()
	if err != nil {
		return "", false
	}
	tok, ok := store.Get(name)
	if !ok || tok.RefreshToken == "" || tok.TokenEndpoint == "" {
		return "", false
	}
	meta := &mcp.AuthServerMetadata{TokenEndpoint: tok.TokenEndpoint}
	fresh, err := mcp.Refresh(context.Background(), nil, meta, tok.ClientID, tok.RefreshToken, "")
	if err != nil {
		return "", false
	}
	fresh.TokenEndpoint = tok.TokenEndpoint
	fresh.ClientID = tok.ClientID
	if fresh.RefreshToken == "" {
		fresh.RefreshToken = tok.RefreshToken
	}
	if err := store.Put(name, fresh); err != nil {
		return "", false
	}
	return fresh.AccessToken, true
}
