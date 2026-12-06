package credentials

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// SecretStore is the credential storage surface implemented by the encrypted
// file vault and by OS keyring stores.
type SecretStore interface {
	Put(name, secret string) error
	Get(name string) (string, error)
	Delete(name string) error
	Names() []string
	Has(name string) bool
}

var _ SecretStore = (*Vault)(nil)

// Keyring is an OS credential manager.
type Keyring interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	Delete(service, account string) error
}

// KeyringStore keeps secrets in the OS keyring and a names-only index on disk
// (0600) because keyrings are not portably enumerable.
type KeyringStore struct {
	keyring Keyring
	service string
	index   string
	mu      sync.Mutex
	names   map[string]bool
}

// NewKeyringStore loads the names index.
func NewKeyringStore(k Keyring, service, indexPath string) (*KeyringStore, error) {
	if k == nil {
		return nil, fmt.Errorf("no keyring")
	}
	if service == "" {
		service = "nimcode"
	}
	s := &KeyringStore{keyring: k, service: service, index: indexPath, names: map[string]bool{}}
	data, err := os.ReadFile(indexPath)
	if err == nil {
		var names []string
		if err := json.Unmarshal(data, &names); err != nil {
			return nil, fmt.Errorf("credential index %s is corrupt: %w", indexPath, err)
		}
		for _, n := range names {
			s.names[n] = true
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return s, nil
}

// Put stores a secret in the keyring.
func (s *KeyringStore) Put(name, secret string) error {
	if err := validName(name); err != nil {
		return err
	}
	if secret == "" {
		return fmt.Errorf("credential value is empty")
	}
	if err := s.keyring.Set(s.service, name, secret); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.names[name] = true
	return s.saveLocked()
}

// Get retrieves a secret.
func (s *KeyringStore) Get(name string) (string, error) {
	s.mu.Lock()
	known := s.names[name]
	s.mu.Unlock()
	if !known {
		return "", fmt.Errorf("credential %q not found", name)
	}
	return s.keyring.Get(s.service, name)
}

// Delete removes a secret.
func (s *KeyringStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.names[name] {
		return fmt.Errorf("credential %q not found", name)
	}
	if err := s.keyring.Delete(s.service, name); err != nil {
		return err
	}
	delete(s.names, name)
	return s.saveLocked()
}

// Names lists credential names (never values).
func (s *KeyringStore) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.names))
	for n := range s.names {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Has reports whether a credential exists.
func (s *KeyringStore) Has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.names[name]
}

func (s *KeyringStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.index), 0o700); err != nil {
		return err
	}
	names := make([]string, 0, len(s.names))
	for n := range s.names {
		names = append(names, n)
	}
	sort.Strings(names)
	data, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return os.WriteFile(s.index, data, 0o600)
}

// secretTool is the Linux Secret Service command-line client.
type secretTool struct{ bin string }

func (s *secretTool) Get(service, account string) (string, error) {
	out, err := exec.Command(s.bin, "lookup", "service", service, "account", account).Output()
	if err != nil {
		return "", fmt.Errorf("keyring lookup failed: %w", err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func (s *secretTool) Set(service, account, secret string) error {
	cmd := exec.Command(s.bin, "store", "--label", "NimCode credential", "service", service, "account", account)
	cmd.Stdin = strings.NewReader(secret)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("keyring store failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *secretTool) Delete(service, account string) error {
	return exec.Command(s.bin, "clear", "service", service, "account", account).Run()
}

// DetectKeyring returns an OS keyring when one is safely usable. Only the
// Linux Secret Service client is supported because it accepts secrets on
// stdin; the macOS 'security' tool takes them as arguments, which would expose
// them in the process list.
func DetectKeyring() (Keyring, string, bool) {
	if p, err := exec.LookPath("secret-tool"); err == nil {
		return &secretTool{bin: p}, "OS keyring (Secret Service)", true
	}
	return nil, "", false
}

// OpenPreferred uses an OS keyring when available, otherwise the encrypted
// file vault. It returns a label describing the chosen backend.
func OpenPreferred(vaultPath, keyPath, indexPath string) (SecretStore, string, error) {
	if k, label, ok := DetectKeyring(); ok {
		store, err := NewKeyringStore(k, "nimcode", indexPath)
		if err == nil {
			return store, label, nil
		}
	}
	v, err := Open(vaultPath, keyPath)
	return v, "encrypted file vault", err
}
