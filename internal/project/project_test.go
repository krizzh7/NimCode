package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissing(t *testing.T) {
	text, name, err := Load(t.TempDir())
	if err != nil || text != "" || name != "" {
		t.Fatalf("text=%q name=%q err=%v", text, name, err)
	}
}

func TestWriteAndLoad(t *testing.T) {
	root := t.TempDir()
	p, err := WriteTemplate(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteTemplate(root); err == nil {
		t.Fatal("template overwrote an existing file")
	}
	text, name, err := Load(root)
	if err != nil || name != FileName || !strings.Contains(text, "Build and test") {
		t.Fatalf("text=%q name=%q err=%v", text, name, err)
	}
	_ = p
}

func TestAgentsFallbackAndBound(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("x", MaxBytes+100)
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	text, name, err := Load(root)
	if err != nil || name != "AGENTS.md" {
		t.Fatalf("name=%q err=%v", name, err)
	}
	if len(text) != MaxBytes {
		t.Fatalf("not bounded: %d", len(text))
	}
	os.WriteFile(filepath.Join(root, FileName), []byte("preferred"), 0o644)
	text, name, _ = Load(root)
	if name != FileName || text != "preferred" {
		t.Fatalf("preference: %q %q", name, text)
	}
}
