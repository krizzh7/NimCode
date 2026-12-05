package diff

import "testing"

func TestUnified(t *testing.T) {
	text, err := Unified("main.go", "package main\n\nfunc old() {}\n", "package main\n\nfunc new() {}\n")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(text, "--- a/main.go") || !contains(text, "+++ b/main.go") {
		t.Fatalf("missing headers:\n%s", text)
	}
	if !contains(text, "-func old()") || !contains(text, "+func new()") {
		t.Fatalf("missing hunks:\n%s", text)
	}
	added, removed := Stats(text)
	if added == 0 || removed == 0 {
		t.Fatalf("stats add=%d del=%d", added, removed)
	}
}

func TestNewFile(t *testing.T) {
	text, err := Unified("hello.txt", "", "hello\n")
	if err != nil {
		t.Fatal(err)
	}
	if !contains(text, "+hello") {
		t.Fatalf("%s", text)
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && index(s, sub) >= 0)
}

func index(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
