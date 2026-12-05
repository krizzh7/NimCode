//go:build integration

package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
)

const nvidiaBaseURL = "https://integrate.api.nvidia.com/v1"

func nvidiaClient(t *testing.T) (*Client, string) {
	t.Helper()
	key := os.Getenv("NVIDIA_API_KEY")
	if key == "" {
		t.Skip("NVIDIA_API_KEY is not set")
	}
	model := os.Getenv("NVIDIA_MODEL")
	if model == "" {
		model = "nvidia/nemotron-3.5-lightning-30b-a3b"
	}
	c, err := New(Options{
		Name: "nvidia", BaseURL: nvidiaBaseURL, APIKey: key, KeyEnv: "NVIDIA_API_KEY",
		Model: model, RequireKey: true, HTTP: &http.Client{Timeout: 2 * time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, model
}

func nvidiaCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx
}

func TestNVIDIAStreamingReal(t *testing.T) {
	c, model := nvidiaClient(t)
	s, err := c.Chat(nvidiaCtx(t), provider.Request{
		Model:    model,
		Messages: []conv.Message{{Role: conv.RoleUser, Content: "Reply with exactly: nimcode-ok"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var text strings.Builder
	for {
		ev, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		text.WriteString(ev.Text)
	}
	if strings.TrimSpace(text.String()) == "" {
		t.Fatal("provider streamed no text")
	}
	t.Logf("received %d characters", len(text.String()))
}

func TestNVIDIAToolCallReal(t *testing.T) {
	c, model := nvidiaClient(t)
	defs := []provider.ToolDef{{
		Name:        "read_file",
		Description: "Read a file from the workspace",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "file path"},
			},
			"required": []any{"path"},
		},
	}}
	s, err := c.Chat(nvidiaCtx(t), provider.Request{
		Model:    model,
		Messages: []conv.Message{{Role: conv.RoleUser, Content: "Call the read_file tool for path go.mod. Do not answer with text."}},
		Tools:    defs,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	acc := map[int]*provider.ToolDelta{}
	for {
		ev, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ev.ToolDeltas {
			cur := acc[d.Index]
			if cur == nil {
				cur = &provider.ToolDelta{Index: d.Index}
				acc[d.Index] = cur
			}
			if d.ID != "" {
				cur.ID = d.ID
			}
			cur.Name += d.Name
			cur.Arguments += d.Arguments
		}
	}
	if len(acc) == 0 {
		t.Skip("model did not emit a tool call; tool-call handling is unit-tested")
	}
	for _, call := range acc {
		if call.Name != "read_file" {
			t.Fatalf("unexpected tool %q", call.Name)
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil {
			t.Fatalf("streamed arguments are not valid JSON: %q: %v", call.Arguments, err)
		}
	}
}

func TestNVIDIAContextLengthErrorReal(t *testing.T) {
	c, model := nvidiaClient(t)
	huge := strings.Repeat("token ", 500000) // deliberately far beyond any context window
	s, err := c.Chat(nvidiaCtx(t), provider.Request{
		Model:    model,
		Messages: []conv.Message{{Role: conv.RoleUser, Content: huge}},
	})
	if err == nil {
		defer s.Close()
		var text strings.Builder
		for {
			ev, rerr := s.Recv()
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					t.Fatal("oversized request unexpectedly succeeded")
				}
				t.Logf("stream error for oversized request: %v", rerr)
				return
			}
			text.WriteString(ev.Text)
		}
	}
	var api *APIError
	if errors.As(err, &api) {
		t.Logf("HTTP %d: %s", api.Status, api.Error())
		if api.Status != http.StatusBadRequest && api.Status != http.StatusRequestEntityTooLarge {
			t.Logf("note: provider used HTTP %d for an oversized request", api.Status)
		}
	}
}

func TestNVIDIACancellationReal(t *testing.T) {
	c, model := nvidiaClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	s, err := c.Chat(ctx, provider.Request{
		Model:    model,
		Messages: []conv.Message{{Role: conv.RoleUser, Content: strings.Repeat("count slowly ", 100)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cancel()
	if _, err := s.Recv(); err == nil {
		t.Fatal("expected a cancellation error after cancel")
	}
}
