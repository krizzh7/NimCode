package review

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/provider"
)

func rulesOf(r Report) map[string]bool {
	m := map[string]bool{}
	for _, f := range r.Findings {
		m[f.Rule] = true
	}
	return m
}

const dangerousPatch = `diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -1,3 +1,8 @@
 package a
 
+import "crypto/tls"
+
 func A() {
+	tr := &tls.Config{InsecureSkipVerify: true}
+	apiKey := "sk-abcdefghijklmnop123456"
+	_ = tr
+	_ = apiKey
 }
`

func TestAnalyzeDiffDangerous(t *testing.T) {
	r := AnalyzeDiff(dangerousPatch)
	if r.Files != 1 || r.Added == 0 {
		t.Fatalf("counts: %+v", r)
	}
	got := rulesOf(r)
	for _, want := range []string{"insecure-tls", "hardcoded-secret"} {
		if !got[want] {
			t.Fatalf("missing %s in %+v", want, r.Findings)
		}
	}
	var tlsFinding Finding
	for _, f := range r.Findings {
		if f.Rule == "insecure-tls" {
			tlsFinding = f
		}
	}
	if tlsFinding.File != "a.go" || tlsFinding.Line != 6 {
		t.Fatalf("location: %+v", tlsFinding)
	}
	if tlsFinding.Severity != High {
		t.Fatalf("severity: %s", tlsFinding.Severity)
	}
	if !strings.Contains(r.Render(), "HIGH") {
		t.Fatalf("render:\n%s", r.Render())
	}
	if r.Highest() != Critical {
		t.Fatalf("highest: %s", r.Highest())
	}
}

func TestHunkLineNumbers(t *testing.T) {
	patch := `--- a/x
+++ b/x
@@ -10,2 +10,3 @@
 context
+added one
+added two
`
	pd := parsePatch(patch)
	if len(pd.Added) != 2 || pd.Added[0].Line != 11 || pd.Added[1].Line != 12 {
		t.Fatalf("added: %+v", pd.Added)
	}
}

func TestRemovedPermissionCheck(t *testing.T) {
	patch := `--- a/perm.go
+++ b/perm.go
@@ -1,3 +1,2 @@
 func Decide(choice Choice) {
-	if !permissions.Allowed(choice) {
 		return
`
	r := AnalyzeDiff(patch)
	if !rulesOf(r)["removed-permission-check"] {
		t.Fatalf("finding missing: %+v", r.Findings)
	}
	replaced := `--- a/perm.go
+++ b/perm.go
@@ -1,3 +1,3 @@
 func Decide(choice Choice) {
-	if !permissions.Allowed(choice) {
+	if !permissions.Allowed(choice) && extra {
 		return
`
	if rulesOf(AnalyzeDiff(replaced))["removed-permission-check"] {
		t.Fatal("reported despite replacement")
	}
}

func TestTestsRemoved(t *testing.T) {
	patch := `--- a/x_test.go
+++ b/x_test.go
@@ -1,5 +1,1 @@
-func TestOne(t *testing.T) {}
-func TestTwo(t *testing.T) {}
-func TestThree(t *testing.T) {}
-func TestFour(t *testing.T) {}
+// removed
`
	r := AnalyzeDiff(patch)
	if !rulesOf(r)["tests-removed"] {
		t.Fatalf("findings: %+v", r.Findings)
	}
}

func TestMissingTestsInfo(t *testing.T) {
	patch := `--- a/lib.go
+++ b/lib.go
@@ -1,1 +1,2 @@
 package lib
+func New() {}
`
	r := AnalyzeDiff(patch)
	if !rulesOf(r)["no-test-changes"] {
		t.Fatalf("findings: %+v", r.Findings)
	}
}

func TestCleanDiffAndComments(t *testing.T) {
	patch := `--- a/x.go
+++ b/x.go
@@ -1,2 +1,4 @@
 package x
+// do not call eval( on user input
+func Add(a, b int) int { return a + b }
`
	r := AnalyzeDiff(patch)
	for _, f := range r.Findings {
		if f.Severity >= Medium {
			t.Fatalf("unexpected finding: %+v", f)
		}
	}
}

func TestEvidenceRequiredForModelFindings(t *testing.T) {
	contents := map[string]string{"a.go": "package a\n\nfunc A() {\n\tx := 1\n\t_ = x\n}\n"}
	cases := []struct {
		name string
		in   modelFinding
		ok   bool
	}{
		{"valid", modelFinding{Severity: "high", File: "a.go", Line: 4, Title: "unused", Detail: "d", Evidence: "x := 1"}, true},
		{"unknown file", modelFinding{Severity: "high", File: "nope.go", Line: 1, Title: "t"}, false},
		{"line out of range", modelFinding{Severity: "high", File: "a.go", Line: 99, Title: "t"}, false},
		{"hallucinated evidence", modelFinding{Severity: "high", File: "a.go", Line: 3, Title: "t", Evidence: "os.Exit(1)"}, false},
		{"nearby evidence", modelFinding{Severity: "low", File: "a.go", Line: 3, Title: "t", Evidence: "x := 1"}, true},
		{"empty title", modelFinding{Severity: "low", File: "a.go", Line: 3}, false},
	}
	for _, c := range cases {
		_, ok := validateModelFinding(c.in, contents)
		if ok != c.ok {
			t.Fatalf("%s: got %v want %v", c.name, ok, c.ok)
		}
	}
}

type fakeStream struct{ text string }

func (s *fakeStream) Recv() (provider.Event, error) {
	if s.text == "" {
		return provider.Event{}, io.EOF
	}
	t := s.text
	s.text = ""
	return provider.Event{Text: t}, nil
}
func (s *fakeStream) Close() error { return nil }

type fakeProvider struct{ reply string }

func (p *fakeProvider) Name() string    { return "fake" }
func (p *fakeProvider) Model() string   { return "review-model" }
func (p *fakeProvider) SetModel(string) {}
func (p *fakeProvider) BaseURL() string { return "http://fake" }
func (p *fakeProvider) Capabilities() provider.Capabilities {
	return provider.Capabilities{Streaming: true}
}
func (p *fakeProvider) Chat(context.Context, provider.Request) (provider.Stream, error) {
	return &fakeStream{text: p.reply}, nil
}

func TestLLMReviewerValidatesFindings(t *testing.T) {
	reply := "```json\n[" +
		`{"severity":"high","file":"a.go","line":3,"title":"nil deref","detail":"A can return nil","evidence":"func A"},` +
		`{"severity":"high","file":"missing.go","line":1,"title":"hallucinated"},` +
		`{"severity":"high","file":"a.go","line":99,"title":"bad line"},` +
		`{"severity":"high","file":"a.go","line":3,"title":"bad evidence","evidence":"os.Exit(1)"}` +
		"]\n```"
	r := &LLMReviewer{Provider: &fakeProvider{reply: reply}}
	contents := map[string]string{"a.go": "package a\n\nfunc A() {}\n"}
	findings, rejected, err := r.Review(context.Background(), dangerousPatch, contents)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].Title != "nil deref" {
		t.Fatalf("findings: %+v", findings)
	}
	if rejected != 3 {
		t.Fatalf("rejected: %d", rejected)
	}
	if findings[0].Source != "model" || findings[0].Severity != High {
		t.Fatalf("finding: %+v", findings[0])
	}
}

func TestExtractJSONArray(t *testing.T) {
	cases := map[string]string{
		"```json\n[{\"a\":1}]\n```":       "fenced",
		"Here you go: [{\"a\":1}] thanks": "prose",
		"[]":                              "empty",
	}
	for in, name := range cases {
		raw, err := extractJSONArray(in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.HasPrefix(string(raw), "[") || !strings.HasSuffix(string(raw), "]") {
			t.Fatalf("%s: %q", name, raw)
		}
	}
	if _, err := extractJSONArray("no array here"); err == nil {
		t.Fatal("expected error")
	}
}

func TestCombineAndSort(t *testing.T) {
	det := Report{Files: 1, Findings: []Finding{{Rule: "low", Severity: Low, File: "b.go"}}}
	model := []Finding{{Rule: "crit", Severity: Critical, File: "a.go"}, {Rule: "low", Severity: Low, File: "b.go"}}
	got := Combine(det, model, 2)
	if got.Rejected != 2 {
		t.Fatalf("rejected: %d", got.Rejected)
	}
	if len(got.Findings) != 2 {
		t.Fatalf("dedupe failed: %+v", got.Findings)
	}
	if got.Findings[0].Severity != Critical {
		t.Fatalf("not sorted: %+v", got.Findings)
	}
	if got.CountAtLeast(High) != 1 {
		t.Fatalf("count: %d", got.CountAtLeast(High))
	}
}
