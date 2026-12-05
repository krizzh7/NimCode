package sessions

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// encPrefix marks encrypted field values. Rows without it are plaintext and
// remain readable, which keeps existing session databases compatible.
const encPrefix = "enc:v1:"

type contentCipher struct {
	aead cipher.AEAD
}

// loadOrCreateKey returns a 32-byte key. NIMCODE_SESSION_KEY (hex or base64)
// takes precedence and is never written to disk. Otherwise the key file is
// read, or created with 0600 permissions.
func loadOrCreateKey(path string) ([]byte, error) {
	if env := strings.TrimSpace(os.Getenv("NIMCODE_SESSION_KEY")); env != "" {
		key, err := decodeKey(env)
		if err != nil {
			return nil, fmt.Errorf("NIMCODE_SESSION_KEY: %w", err)
		}
		return key, nil
	}
	if path == "" {
		return nil, fmt.Errorf("session key path is empty")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("session key %s must not be a symlink", path)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("session key %s is not a regular file", path)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("session key %s has insecure permissions %04o; run: chmod 600 %s", path, info.Mode().Perm(), path)
		}
	}
	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) != 32 {
			return nil, fmt.Errorf("session key %s must be 32 bytes", path)
		}
		return data, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return loadOrCreateKey(path)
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

func decodeKey(s string) ([]byte, error) {
	if len(s) == 64 {
		if b, err := hex.DecodeString(s); err == nil {
			return b, nil
		}
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, fmt.Errorf("must be 32 bytes encoded as 64 hex characters or base64")
}

func newContentCipher(key []byte) (*contentCipher, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &contentCipher{aead: aead}, nil
}

func (c *contentCipher) encrypt(s string) (string, error) {
	if s == "" || strings.HasPrefix(s, encPrefix) {
		return s, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(s), nil)
	return encPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *contentCipher) decrypt(s string) (string, error) {
	if !strings.HasPrefix(s, encPrefix) {
		return s, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(s, encPrefix))
	if err != nil {
		return "", err
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", fmt.Errorf("encrypted value is too short")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("wrong session key or corrupt value")
	}
	return string(plain), nil
}
