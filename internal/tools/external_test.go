package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/provider"
)

func TestExternalTool(t *testing.T) {
	e, _, _ := newExec(t)
	e.Extra = []ExternalTool{{
		Def: provider.ToolDef{
			Name:        "mcp_echo",
			Description: "Echo text from an MCP server",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"text": map[string]any{"type": "string"}},
				"required":   []any{"text"},
			},
		},
		Class: permissions.ClassExec,
		Run: func(_ context.Context, args map[string]any) (Result, error) {
			return Result{Output: "echo: " + args["text"].(string)}, nil
		},
	}}
	defs := e.Definitions()
	found := false
	for _, d := range defs {
		if d.Name == "mcp_echo" {
			found = true
		}
	}
	if !found {
		t.Fatal("external tool not advertised")
	}
	if e.ClassOf("mcp_echo") != permissions.ClassExec {
		t.Fatalf("class: %s", e.ClassOf("mcp_echo"))
	}
	out := call(e, "mcp_echo", `{"text":"hi"}`)
	if out.Err != nil || !strings.Contains(out.Result.Output, "echo: hi") {
		t.Fatalf("outcome: %+v", out)
	}
	// Validation still applies to runtime tools.
	out = call(e, "mcp_echo", `{"text":"hi","extra":1}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "unknown field") {
		t.Fatalf("validation bypassed: %v", out.Err)
	}
	out = call(e, "mcp_echo", `{}`)
	if out.Err == nil || !strings.Contains(out.Err.Error(), "missing required") {
		t.Fatalf("required field bypassed: %v", out.Err)
	}
}
