package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeKeyring struct {
	data map[string]string
	err  error
}

func newFake() *fakeKeyring { return &fakeKeyring{data: map[string]string{}} }

func (f *fakeKeyring) Get(service, account string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	v, ok := f.data[service+"/"+account]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}
func (f *fakeKeyring) Set(service, account, secret string) error {
	if f.err != nil {
		return f.err
	}
	f.data[service+"/"+account] = secret
	return nil
}
func (f *fakeKeyring) Delete(service, account string) error {
	if f.err != nil {
		return f.err
	}
	delete(f.data, service+"/"+account)
	return nil
}

func TestKeyringStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, "credentials.index")
	kr := newFake()
	s, err := NewKeyringStore(kr, "nimcode", index)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put("nvidia.primary", "super-secret-value"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get("nvidia.primary"); err != nil || got != "super-secret-value" {
		t.Fatalf("get: %q %v", got, err)
	}
	if !s.Has("nvidia.primary") || s.Has("missing") {
		t.Fatal("has is wrong")
	}
	// The index contains names only, never the secret.
	raw, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "super-secret-value") {
		t.Fatal("secret written to the index")
	}
	info, _ := os.Stat(index)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("index permissions: %04o", info.Mode().Perm())
	}
	// Reopen reads the persisted index.
	s2, err := NewKeyringStore(kr, "nimcode", index)
	if err != nil {
		t.Fatal(err)
	}
	if names := s2.Names(); len(names) != 1 || names[0] != "nvidia.primary" {
		t.Fatalf("names: %v", names)
	}
	if err := s2.Delete("nvidia.primary"); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Get("nvidia.primary"); err == nil {
		t.Fatal("deleted credential readable")
	}
	if err := s2.Delete("nvidia.primary"); err == nil {
		t.Fatal("double delete accepted")
	}
}

func TestKeyringStoreErrors(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, "index")
	kr := newFake()
	s, _ := NewKeyringStore(kr, "nimcode", index)
	if _, err := s.Get("missing"); err == nil {
		t.Fatal("missing credential returned")
	}
	if err := s.Put("bad name", "x"); err == nil {
		t.Fatal("invalid name accepted")
	}
	if err := s.Put("ok", ""); err == nil {
		t.Fatal("empty secret accepted")
	}
	kr.err = errors.New("keyring locked")
	if err := s.Put("ok", "value"); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("keyring error not propagated: %v", err)
	}
	if _, err := NewKeyringStore(nil, "nimcode", index); err == nil {
		t.Fatal("nil keyring accepted")
	}
	os.WriteFile(filepath.Join(dir, "bad.index"), []byte("{not json"), 0o600)
	if _, err := NewKeyringStore(kr, "nimcode", filepath.Join(dir, "bad.index")); err == nil {
		t.Fatal("corrupt index accepted")
	}
}

func TestOpenPreferredFallsBack(t *testing.T) {
	if _, _, ok := DetectKeyring(); ok {
		t.Skip("an OS keyring is available in this environment")
	}
	dir := t.TempDir()
	store, label, err := OpenPreferred(filepath.Join(dir, "v.json"), filepath.Join(dir, "v.key"), filepath.Join(dir, "v.index"))
	if err != nil {
		t.Fatal(err)
	}
	if label != "encrypted file vault" {
		t.Fatalf("label: %s", label)
	}
	if err := store.Put("x", "y"); err != nil {
		t.Fatal(err)
	}
}
