package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/agent"
	"github.com/nimcode/nimcode/internal/config"
	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/orchestra"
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

type stubTeamRunner struct{}

func (stubTeamRunner) RunStage(_ context.Context, req orchestra.StageRequest, emit func(agent.Event)) (orchestra.StageResult, error) {
	if emit != nil {
		emit(agent.Event{Kind: agent.EventText, Text: "stage output"})
	}
	text := "Stage output with enough detail to satisfy the architect completion criterion: inspect the files, implement the change, add tests, and verify."
	return orchestra.StageResult{Text: text, Files: []string{string(req.Stage.Role) + ".go"}}, nil
}

func TestTeamRunPersistsSummary(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.Team = orchestra.New(stubTeamRunner{})
	var done bool
	err = a.RunTeam(context.Background(), "add a feature", func(ev agent.Event) {
		if ev.Kind == agent.EventDone {
			done = true
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !done {
		t.Fatal("no done event")
	}
	msgs, err := a.Store.Messages(context.Background(), a.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range msgs {
		if strings.Contains(msg.Content, "[team run]") && strings.Contains(msg.Content, "## architect") {
			found = true
		}
	}
	if !found {
		t.Fatalf("team summary not persisted: %+v", msgs)
	}
}

func TestReviewIntegration(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "T")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-qm", "init")
	changed := "package main\n\nimport \"crypto/tls\"\n\nvar c = &tls.Config{InsecureSkipVerify: true}\n"
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, "http://127.0.0.1:1")
	cfg.Workspace = dir
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: false})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	rep, err := a.Review(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range rep.Findings {
		if f.Rule == "insecure-tls" && f.File == "main.go" && f.Line == 5 {
			found = true
		}
	}
	if !found {
		t.Fatalf("insecure-tls not found: %+v", rep.Findings)
	}
}

func TestRecoveryAfterFailedTask(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"made.txt\",\"content\":\"agent\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"stop here"}}`)
	}))
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Send(context.Background(), "make a file then fail", nil); err == nil {
		t.Fatal("expected the send to fail")
	}
	plan := a.RecoveryPlan()
	if plan == nil {
		t.Fatal("no recovery plan")
	}
	if len(plan.Restorable) != 1 || plan.Restorable[0] != "made.txt" {
		t.Fatalf("plan: %+v", plan)
	}
	recovered, conflicts, err := a.RecoverLast(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 1 || len(conflicts) != 0 {
		t.Fatalf("recovered=%v conflicts=%v", recovered, conflicts)
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspace, "made.txt")); !os.IsNotExist(err) {
		t.Fatal("file was not removed")
	}
}

func TestCompareModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer from %s\"},\"finish_reason\":\"stop\"}]}\n\n", body.Model)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	cfg.Models = []string{"model-b", "model-c"}
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	histBefore := len(a.Agent.History())
	modeBefore := a.Agent.GetMode()
	results := a.Compare(context.Background(), "compare this prompt", nil)
	if len(results) != 3 {
		t.Fatalf("results: %d", len(results))
	}
	if results[0].Model != cfg.Model || results[1].Model != "model-b" || results[2].Model != "model-c" {
		t.Fatalf("models: %+v", results)
	}
	for _, r := range results {
		if r.Err != nil || !strings.Contains(r.Text, r.Model) {
			t.Fatalf("bad result: %+v", r)
		}
		if r.Duration <= 0 {
			t.Fatalf("no duration recorded: %+v", r)
		}
	}
	if len(a.Agent.History()) != histBefore || a.Agent.GetMode() != modeBefore {
		t.Fatal("main conversation state was not restored")
	}
	if a.Provider.Model() != cfg.Model || a.Agent.DisableTools {
		t.Fatal("provider or tool settings were not restored")
	}
}

func TestCompareRecordsFailures(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Model == "model-b" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"model is not available"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	cfg := testConfig(t, srv.URL)
	cfg.Models = []string{"model-b"}
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	results := a.Compare(context.Background(), "prompt", nil)
	if len(results) != 2 {
		t.Fatalf("results: %d", len(results))
	}
	if results[0].Err != nil {
		t.Fatalf("first model failed: %+v", results[0])
	}
	if results[1].Err == nil || results[1].Text != "" {
		t.Fatalf("failure was not recorded honestly: %+v", results[1])
	}
}
