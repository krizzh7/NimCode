// Package credentials stores provider secrets encrypted at rest.
//
// The vault is an AES-256-GCM encrypted JSON file (0600) with a per-record
// random nonce. Its key is separate from the session-encryption key: either
// NIMCODE_CREDENTIAL_KEY (32 bytes hex/base64) or a 0600 key file. No secret is
// ever returned by listing operations or included in error messages.
//
// An OS keyring can implement the same Vault surface later; the file vault is
// the portable fallback.
package credentials

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// KeyEnv names the environment variable holding the vault key.
const KeyEnv = "NIMCODE_CREDENTIAL_KEY"

const encPrefix = "enc:v1:"

// Vault stores named secrets encrypted at rest.
type Vault struct {
	path string
	mu   sync.Mutex
	aead cipher.AEAD
	data map[string]string
}

// Open loads or creates the vault and its key.
func Open(path, keyPath string) (*Vault, error) {
	key, err := loadKey(keyPath)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	v := &Vault{path: path, aead: aead, data: map[string]string{}}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(raw, &v.data); err != nil {
			return nil, fmt.Errorf("credential vault %s is corrupt: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if v.data == nil {
		v.data = map[string]string{}
	}
	return v, nil
}

// loadKey reads the vault key from the environment or a 0600 key file.
func loadKey(keyPath string) ([]byte, error) {
	if env := strings.TrimSpace(os.Getenv(KeyEnv)); env != "" {
		if b, err := hex.DecodeString(env); err == nil && len(b) == 32 {
			return b, nil
		}
		if b, err := base64.StdEncoding.DecodeString(env); err == nil && len(b) == 32 {
			return b, nil
		}
		return nil, fmt.Errorf("%s must be 32 bytes encoded as hex or base64", KeyEnv)
	}
	if keyPath == "" {
		return nil, fmt.Errorf("credential key path is empty")
	}
	if info, err := os.Lstat(keyPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("credential key %s must not be a symlink", keyPath)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("credential key %s is not a regular file", keyPath)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("credential key %s has insecure permissions %04o; run: chmod 600 %s", keyPath, info.Mode().Perm(), keyPath)
		}
	}
	if data, err := os.ReadFile(keyPath); err == nil {
		if len(data) != 32 {
			return nil, fmt.Errorf("credential key %s must be 32 bytes", keyPath)
		}
		return data, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(keyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return loadKey(keyPath)
		}
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	return key, nil
}

func (v *Vault) encrypt(secret string) (string, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := v.aead.Seal(nonce, nonce, []byte(secret), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (v *Vault) decrypt(record string) (string, error) {
	if !strings.HasPrefix(record, encPrefix) {
		return "", errors.New("credential record is not encrypted")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(record, encPrefix))
	if err != nil {
		return "", fmt.Errorf("credential record is corrupt")
	}
	ns := v.aead.NonceSize()
	if len(raw) < ns {
		return "", fmt.Errorf("credential record is corrupt")
	}
	plain, err := v.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("credential cannot be decrypted (wrong key or corrupt record)")
	}
	return string(plain), nil
}

func validName(name string) error {
	if name == "" || len(name) > 128 {
		return fmt.Errorf("credential name must be 1-128 characters")
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return fmt.Errorf("credential name %q may only contain letters, digits, dot, underscore, and dash", name)
		}
	}
	return nil
}

// Put stores or replaces a secret.
func (v *Vault) Put(name, secret string) error {
	if err := validName(name); err != nil {
		return err
	}
	if secret == "" {
		return fmt.Errorf("credential value is empty")
	}
	record, err := v.encrypt(secret)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.data[name] = record
	return v.saveLocked()
}

// Get returns a secret. The error never contains the secret.
func (v *Vault) Get(name string) (string, error) {
	v.mu.Lock()
	record, ok := v.data[name]
	v.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("credential %q not found", name)
	}
	return v.decrypt(record)
}

// Delete removes a secret.
func (v *Vault) Delete(name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.data[name]; !ok {
		return fmt.Errorf("credential %q not found", name)
	}
	delete(v.data, name)
	return v.saveLocked()
}

// Names lists stored credential names (never values).
func (v *Vault) Names() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]string, 0, len(v.data))
	for name := range v.data {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Has reports whether a credential exists.
func (v *Vault) Has(name string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, ok := v.data[name]
	return ok
}

func (v *Vault) saveLocked() error {
	raw, err := json.MarshalIndent(v.data, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(v.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vault-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, v.path)
}
