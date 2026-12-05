package redact

import "testing"

func TestStringRedactsSecrets(t *testing.T) {
	in := "key nvapi-abcdefghijklmnopqrstuvwxyz and sk-abcdefghijklmnopqrstuvwxyz Bearer abcdefghijklmnop"
	out := String(in, []string{"nvapi-abcdefghijklmnopqrstuvwxyz"})
	if stringsContains(out, "nvapi-abcdefghijklmnopqrstuvwxyz") || stringsContains(out, "sk-abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("secret leaked: %s", out)
	}
	if !stringsContains(out, "[REDACTED]") {
		t.Fatalf("expected redaction marker: %s", out)
	}
}

func TestShortSecretIgnored(t *testing.T) {
	out := String("token cat", []string{"cat"})
	if out != "token cat" {
		t.Fatalf("short value was redacted: %q", out)
	}
}

func stringsContains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(func() bool { return contains(s, sub) })())
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
