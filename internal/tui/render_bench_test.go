package tui

import (
	"fmt"
	"testing"

	"github.com/nimcode/nimcode/internal/tools"
)

const benchMarkdown = "# Analysis\n\nNimCode streams Markdown with `inline code`, lists, and fenced blocks.\n\n" +
	"- workspace containment is canonical\n- permissions are centralized\n- recovery preserves user work\n\n" +
	"```go\nfunc Resolve(root, p string) (string, error) {\n\tabs := filepath.Join(root, p)\n\treturn filepath.EvalSymlinks(abs)\n}\n```\n\n" +
	"A closing paragraph with a [link](https://example.com) and **emphasis**.\n"

func BenchmarkRenderMarkdown(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		// Content changes every iteration, as it does while streaming; this
		// measures real rendering rather than cache hits.
		_ = renderMarkdown(fmt.Sprintf("%s\n\niteration %d", benchMarkdown, i), 100, "dark")
	}
}

func BenchmarkModelView(b *testing.B) {
	m, _ := testModel(b)
	m.items = []chatItem{
		{kind: "user", text: "explain the permission engine"},
		{kind: "assistant", text: benchMarkdown},
		{kind: "tool", call: &tools.Call{ID: "1", Name: "read_file", Arguments: `{"path":"internal/permissions/permissions.go"}`},
			state: "ok", outcome: &tools.Outcome{Call: tools.Call{Name: "read_file"}, Result: tools.Result{Output: "package permissions\n", Duration: 1200000}}},
		{kind: "notice", text: "mode: plan"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.renderItems()
		_ = m.View()
	}
}

func BenchmarkStreamingAppend(b *testing.B) {
	m, _ := testModel(b)
	m.streaming = true
	m.items = []chatItem{{kind: "assistant"}}
	chunk := "a streamed chunk of model text with some words in it. "
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.items[0].text += chunk
		m.renderItems()
	}
}
