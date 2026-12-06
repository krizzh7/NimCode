package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/tools"
)

func TestPluginManagement(t *testing.T) {
	cfg := testConfig(t, "http://127.0.0.1:1")
	cfg.Plugins.Enabled = true
	a, err := New(context.Background(), cfg, permissions.PolicyApprover{Auto: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	src := filepath.Join(t.TempDir(), "hello")
	if err := os.WriteFile(src, []byte("#!/bin/sh\n# description: Hello plugin\necho hi $1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst, err := a.AddPlugin(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddPlugin(src); err == nil {
		t.Fatal("duplicate install accepted")
	}
	found := false
	for _, d := range a.Exec.Definitions() {
		if d.Name == "plugin_hello" {
			found = true
		}
	}
	if !found {
		t.Fatal("plugin tool not registered")
	}
	out := a.Exec.Execute(context.Background(), tools.Call{ID: "1", Name: "plugin_hello", Arguments: `{"input":"world"}`})
	if out.Err != nil || !strings.Contains(out.Result.Output, "hi world") {
		t.Fatalf("plugin execution: %+v", out)
	}
	if err := a.RemovePlugin("hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("plugin file was not removed")
	}
	for _, d := range a.Exec.Definitions() {
		if d.Name == "plugin_hello" {
			t.Fatal("plugin tool remained registered")
		}
	}
	if err := a.ReloadPlugins(); err != nil {
		t.Fatal(err)
	}
}
