package commands

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	c, ok := Parse("  /model nvidia/llama ")
	if !ok || c.Name != "model" || !reflect.DeepEqual(c.Args, []string{"nvidia/llama"}) {
		t.Fatalf("%+v %v", c, ok)
	}
	c, ok = Parse(`/commit "fix the parser bug"`)
	if !ok || c.Name != "commit" || len(c.Args) != 1 || c.Args[0] != "fix the parser bug" {
		t.Fatalf("%+v", c)
	}
	if _, ok := Parse("hello"); ok {
		t.Fatal("plain text parsed as command")
	}
	if _, ok := Parse("/"); ok {
		t.Fatal("bare slash parsed as command")
	}
}

func TestLookupAndSuggest(t *testing.T) {
	if s, ok := Lookup("/plan"); !ok || s.Name != "plan" {
		t.Fatalf("%+v %v", s, ok)
	}
	if s, ok := Lookup("exit"); !ok || s.Name != "quit" {
		t.Fatalf("alias: %+v %v", s, ok)
	}
	if _, ok := Lookup("nope"); ok {
		t.Fatal("unknown command found")
	}
	got := Suggest("modl", 3)
	if len(got) == 0 || got[0] != "model" {
		t.Fatalf("suggest: %v", got)
	}
	got = Suggest("res", 3)
	if len(got) == 0 || got[0] != "resume" {
		t.Fatalf("prefix suggest: %v", got)
	}
}
