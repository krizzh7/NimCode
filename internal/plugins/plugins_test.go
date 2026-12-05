package plugins

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nimcode/nimcode/internal/permissions"
	"github.com/nimcode/nimcode/internal/tools"
	"github.com/nimcode/nimcode/internal/workspace"
)

func install(t *testing.T, dir, name, script string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadAndExecute(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, "greet", "#!/bin/sh\n# description: Greet someone\necho \"hello $1\"\nif [ -n \"$PLUGIN_SECRET\" ]; then echo \"leaked=$PLUGIN_SECRET\"; fi\n")
	install(t, dir, "slow", "#!/bin/sh\nsleep 5\n")
	os.WriteFile(filepath.Join(dir, "notexec"), []byte("x"), 0o644)
	set, errs := Load(dir)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if set.Count() != 2 {
		t.Fatalf("count: %d", set.Count())
	}
	list := set.List()
	if list[0].Name != "greet" || list[0].Description != "Greet someone" {
		t.Fatalf("plugin: %+v", list[0])
	}

	t.Setenv("PLUGIN_SECRET", "topsecret")
	defs := set.Tools([]string{"PLUGIN_SECRET"}, 5*time.Second, dir)
	ws, err := workspace.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	perm := permissions.NewEngine()
	perm.SetAuto(true)
	e := &tools.Executor{WS: ws, Perm: perm, MaxOutput: 1 << 20, Extra: defs}

	out := e.Execute(context.Background(), tools.Call{ID: "p1", Name: "plugin_greet", Arguments: `{"input":"world"}`})
	if out.Err != nil {
		t.Fatal(out.Err)
	}
	if !strings.Contains(out.Result.Output, "hello world") {
		t.Fatalf("output: %q", out.Result.Output)
	}
	if strings.Contains(out.Result.Output, "topsecret") {
		t.Fatalf("provider secret leaked to plugin: %q", out.Result.Output)
	}
	if bad := e.Execute(context.Background(), tools.Call{ID: "p2", Name: "plugin_greet", Arguments: `{"input":3}`}); bad.Err == nil {
		t.Fatal("argument validation bypassed")
	}

	// Timeout is enforced and reported.
	slow := set.Tools(nil, 100*time.Millisecond, dir)
	idx := -1
	for i := range slow {
		if slow[i].Def.Name == "plugin_slow" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("slow plugin missing")
	}
	e.Extra = slow
	start := time.Now()
	out = e.Execute(context.Background(), tools.Call{ID: "p3", Name: "plugin_slow", Arguments: `{}`})
	if out.Err == nil || !strings.Contains(out.Err.Error(), "timed out") {
		t.Fatalf("timeout not reported: %v", out.Err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout did not terminate promptly")
	}
}

func TestPermissionDenied(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, "x", "#!/bin/sh\necho ran\n")
	set, _ := Load(dir)
	ws, _ := workspace.Open(dir, false)
	perm := permissions.NewEngine() // no auto, no approver
	e := &tools.Executor{WS: ws, Perm: perm, Extra: set.Tools(nil, time.Second, dir)}
	out := e.Execute(context.Background(), tools.Call{ID: "1", Name: "plugin_x", Arguments: `{}`})
	var denied *tools.DeniedError
	if !errorsAs(out.Err, &denied) {
		t.Fatalf("plugin ran without approval: %+v", out)
	}
}

func errorsAs(err error, target any) bool {
	if err == nil {
		return false
	}
	switch t := target.(type) {
	case **tools.DeniedError:
		for e := err; e != nil; {
			if d, ok := e.(*tools.DeniedError); ok {
				*t = d
				return true
			}
			break
		}
	}
	return false
}

func TestMissingDir(t *testing.T) {
	set, errs := Load(filepath.Join(t.TempDir(), "nope"))
	if len(errs) != 0 || set.Count() != 0 {
		t.Fatalf("set=%v errs=%v", set.List(), errs)
	}
}
