package credentials

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func open(t *testing.T) (*Vault, string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.json")
	key := filepath.Join(dir, "vault.key")
	v, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	return v, path, key
}

func TestRoundtripAndPersistence(t *testing.T) {
	v, path, key := open(t)
	secret := "nvapi-super-secret-value-123456"
	if err := v.Put("nvidia.primary", secret); err != nil {
		t.Fatal(err)
	}
	if err := v.Put("openai.backup", "sk-another-secret-value-123"); err != nil {
		t.Fatal(err)
	}
	got, err := v.Get("nvidia.primary")
	if err != nil || got != secret {
		t.Fatalf("get: %q %v", got, err)
	}
	names := v.Names()
	if len(names) != 2 || names[0] != "nvidia.primary" || names[1] != "openai.backup" {
		t.Fatalf("names: %v", names)
	}
	if !v.Has("openai.backup") || v.Has("missing") {
		t.Fatal("has is wrong")
	}
	// The vault file must not contain plaintext.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "sk-another") {
		t.Fatal("secret stored in plaintext")
	}
	// Reopen with the same key.
	v2, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v2.Get("nvidia.primary"); err != nil || got != secret {
		t.Fatalf("reopen: %q %v", got, err)
	}
	if err := v2.Delete("nvidia.primary"); err != nil {
		t.Fatal(err)
	}
	if _, err := v2.Get("nvidia.primary"); err == nil {
		t.Fatal("deleted credential still readable")
	}
	if err := v2.Delete("nvidia.primary"); err == nil {
		t.Fatal("double delete accepted")
	}
}

func TestWrongKeyAndCorruption(t *testing.T) {
	v, path, _ := open(t)
	if err := v.Put("k", "secret-value"); err != nil {
		t.Fatal(err)
	}
	// A different key cannot decrypt.
	otherKey := filepath.Join(t.TempDir(), "other.key")
	os.WriteFile(otherKey, make([]byte, 32), 0o600)
	other, err := Open(path, otherKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Get("k"); err == nil || !strings.Contains(err.Error(), "decrypted") {
		t.Fatalf("wrong key: %v", err)
	}
	// Corrupted record is rejected.
	other.mu.Lock()
	other.data["k"] = "enc:v1:not-valid-base64!!"
	other.mu.Unlock()
	if _, err := other.Get("k"); err == nil {
		t.Fatal("corrupt record accepted")
	}
}

func TestKeySecurity(t *testing.T) {
	dir := t.TempDir()
	insecure := filepath.Join(dir, "insecure.key")
	os.WriteFile(insecure, make([]byte, 32), 0o644)
	if _, err := Open(filepath.Join(dir, "v.json"), insecure); err == nil || !strings.Contains(err.Error(), "insecure permissions") {
		t.Fatalf("insecure key accepted: %v", err)
	}
	real := filepath.Join(dir, "real.key")
	os.WriteFile(real, make([]byte, 32), 0o600)
	link := filepath.Join(dir, "link.key")
	if err := os.Symlink(real, link); err == nil {
		if _, err := Open(filepath.Join(dir, "v2.json"), link); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("symlink key accepted: %v", err)
		}
	}
	t.Setenv(KeyEnv, "short")
	if _, err := Open(filepath.Join(dir, "v3.json"), filepath.Join(dir, "k3")); err == nil {
		t.Fatal("invalid env key accepted")
	}
	keyHex := hex.EncodeToString(make([]byte, 32))
	t.Setenv(KeyEnv, keyHex)
	v, err := Open(filepath.Join(dir, "v4.json"), filepath.Join(dir, "never.key"))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Put("x", "y"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "never.key")); !os.IsNotExist(err) {
		t.Fatal("env key was written to disk")
	}
}

func TestValidationAndMissing(t *testing.T) {
	v, _, _ := open(t)
	if _, err := v.Get("missing"); err == nil {
		t.Fatal("missing credential returned")
	}
	for _, name := range []string{"", "has space", "bad/name", strings.Repeat("x", 129)} {
		if err := v.Put(name, "value"); err == nil {
			t.Fatalf("invalid name accepted: %q", name)
		}
	}
	if err := v.Put("ok", ""); err == nil {
		t.Fatal("empty secret accepted")
	}
}

func TestVaultFilePermissions(t *testing.T) {
	v, path, _ := open(t)
	if err := v.Put("a", "b"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("vault permissions: %04o", info.Mode().Perm())
	}
}
