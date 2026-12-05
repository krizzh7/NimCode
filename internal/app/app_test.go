package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/permissions"
)

func testConfig(t *testing.T, baseURL string) *config.Config {
	t.Helper()
	return &config.Config{
		Provider:       "custom",
		Model:          "mock-model",
		BaseURL:        baseURL,
		APIKeyEnv:      "",
		Workspace:      t.TempDir(),
		Theme:          "mocha",
		Sidebar:        true,
		ShellTimeout:   "5s",
		RequestTimeout: "10s",
		MaxSteps:       3,
		ContextBudget:  4000,
		LogLevel:       "info",
		Permissions:    config.PermissionConfig{TrustReads: true},
		Session:        config.SessionConfig{DataDir: t.TempDir()},
	}
}

func mockServer(t *testing.T, responses ...string) *httptest.Server {
	t.Helper()
	i := 0
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		body := responses[len(responses)-1]
		if i < len(responses) {
			body = responses[i]
		}
		i++
		fmt.Fprintf(w, "data: %s\n\n", body)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

func TestNewSendAndPersist(t *testing.T) {
	srv := mockServer(t, `{"choices":[{"delta":{"content":"hello from the model"},"finish_reason":"stop"}]}`)
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	var events []agent.Event
	var text strings.Builder
	err = a.Send(context.Background(), "say hello", func(ev agent.Event) {
		events = append(events, ev)
		if ev.Kind == agent.EventText {
			text.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if text.String() != "hello from the model" {
		t.Fatalf("text: %q", text.String())
	}
	sawDone := false
	for _, ev := range events {
		if ev.Kind == agent.EventDone && ev.State == agent.StateDone {
			sawDone = true
		}
	}
	if !sawDone {
		t.Fatal("no done event")
	}

	msgs, err := a.Store.Messages(context.Background(), a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Role != conv.RoleUser || msgs[1].Role != conv.RoleAssistant {
		t.Fatalf("persisted messages: %+v", msgs)
	}
	if msgs[1].Content != "hello from the model" {
		t.Fatalf("assistant content: %q", msgs[1].Content)
	}
	sess, err := a.Store.Get(context.Background(), a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Title != "say hello" {
		t.Fatalf("title: %q", sess.Title)
	}
}

func TestResumeLoadsHistory(t *testing.T) {
	srv := mockServer(t,
		`{"choices":[{"delta":{"content":"first answer"},"finish_reason":"stop"}]}`,
		`{"choices":[{"delta":{"content":"second answer"},"finish_reason":"stop"}]}`,
	)
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Send(context.Background(), "first question", nil); err != nil {
		t.Fatal(err)
	}
	id := a.Session.ID

	b, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	msgs, err := b.Resume(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("resumed %d messages", len(msgs))
	}
	if h := b.Agent.History(); len(h) != 2 || h[0].Content != "first question" {
		t.Fatalf("history: %+v", h)
	}
	if err := b.Send(context.Background(), "second question", nil); err != nil {
		t.Fatal(err)
	}
	all, _ := b.Store.Messages(context.Background(), id)
	if len(all) != 4 {
		t.Fatalf("expected 4 persisted messages, got %d", len(all))
	}
}

func TestExportWritesFile(t *testing.T) {
	srv := mockServer(t, `{"choices":[{"delta":{"content":"exported"},"finish_reason":"stop"}]}`)
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Send(context.Background(), "export me", nil); err != nil {
		t.Fatal(err)
	}
	p, err := a.Export(context.Background(), "md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p, ".md") || !strings.HasPrefix(p, cfg.DataDir()) {
		t.Fatalf("path: %s", p)
	}
	if filepath.Dir(p) == cfg.Workspace {
		t.Fatal("export leaked into the workspace")
	}
}
