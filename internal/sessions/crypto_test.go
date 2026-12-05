package sessions

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nimcode/nimcode/internal/conv"
)

func TestEncryptedStoreRoundtrip(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "s.db")
	keyPath := filepath.Join(dir, "session.key")
	st, err := OpenEncrypted(dbPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, err := st.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	content := "secret conversation about the launch codes"
	if err := st.AppendMessage(ctx, sess.ID, conv.Message{
		Role: conv.RoleAssistant, Content: content,
		ToolCalls: []conv.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"secret.txt"}`}},
	}); err != nil {
		t.Fatal(err)
	}
	var stored, storedCalls string
	if err := st.db.QueryRow(`SELECT content, tool_calls FROM messages LIMIT 1`).Scan(&stored, &storedCalls); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, encPrefix) || strings.Contains(stored, "launch codes") {
		t.Fatalf("content not encrypted at rest: %q", stored)
	}
	if !strings.HasPrefix(storedCalls, encPrefix) {
		t.Fatalf("tool calls not encrypted: %q", storedCalls)
	}
	st.Close()

	st2, err := OpenEncrypted(dbPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	msgs, err := st2.Messages(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Content != content {
		t.Fatalf("decrypted messages: %+v", msgs)
	}
	if len(msgs[0].ToolCalls) != 1 || msgs[0].ToolCalls[0].Arguments != `{"path":"secret.txt"}` {
		t.Fatalf("tool calls: %+v", msgs[0].ToolCalls)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key permissions: %v", info.Mode().Perm())
	}
}

func TestEncryptedStoreReadsExistingPlaintext(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "s.db")
	keyPath := filepath.Join(dir, "session.key")
	plain, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, _ := plain.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	plain.AppendMessage(ctx, sess.ID, conv.Message{Role: conv.RoleUser, Content: "old plaintext row"})
	plain.Close()

	enc, err := OpenEncrypted(dbPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	msgs, err := enc.Messages(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Content != "old plaintext row" {
		t.Fatalf("plaintext row not readable: %+v", msgs)
	}
	// New rows are encrypted.
	enc.AppendMessage(ctx, sess.ID, conv.Message{Role: conv.RoleUser, Content: "new row"})
	var stored string
	enc.db.QueryRow(`SELECT content FROM messages ORDER BY seq DESC LIMIT 1`).Scan(&stored)
	if !strings.HasPrefix(stored, encPrefix) {
		t.Fatalf("new row not encrypted: %q", stored)
	}
}

func TestWrongKeyErrors(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "s.db")
	key1 := filepath.Join(dir, "k1")
	key2 := filepath.Join(dir, "k2")
	st, err := OpenEncrypted(dbPath, key1)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, _ := st.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	st.AppendMessage(ctx, sess.ID, conv.Message{Role: conv.RoleUser, Content: "ciphertext"})
	st.Close()

	other, err := OpenEncrypted(dbPath, key2)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Messages(ctx, sess.ID); err == nil {
		t.Fatal("decryption with the wrong key should fail")
	}
}

func TestSessionKeyFromEnv(t *testing.T) {
	dir := t.TempDir()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	t.Setenv("NIMCODE_SESSION_KEY", hex.EncodeToString(key))
	keyPath := filepath.Join(dir, "should-not-exist.key")
	st, err := OpenEncrypted(filepath.Join(dir, "s.db"), keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, _ := st.Create(ctx, Session{Workspace: "/w", Provider: "p", Model: "m"})
	if err := st.AppendMessage(ctx, sess.ID, conv.Message{Role: conv.RoleUser, Content: "from env key"}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatal("env-provided key must not be written to disk")
	}
	st2, err := OpenEncrypted(filepath.Join(dir, "s.db"), keyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	msgs, err := st2.Messages(ctx, sess.ID)
	if err != nil || len(msgs) != 1 || msgs[0].Content != "from env key" {
		t.Fatalf("env key roundtrip: %+v %v", msgs, err)
	}
}

func TestInvalidEnvKeyRejected(t *testing.T) {
	t.Setenv("NIMCODE_SESSION_KEY", "too-short")
	if _, err := OpenEncrypted(filepath.Join(t.TempDir(), "s.db"), filepath.Join(t.TempDir(), "k")); err == nil {
		t.Fatal("invalid env key accepted")
	}
}

func TestInsecureKeyPermissionsRejected(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "k")
	if err := os.WriteFile(keyPath, make([]byte, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := OpenEncrypted(filepath.Join(dir, "s.db"), keyPath)
	if err == nil || !strings.Contains(err.Error(), "insecure permissions") {
		t.Fatalf("insecure key accepted: %v", err)
	}
}

func TestSymlinkKeyRejected(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.key")
	if err := os.WriteFile(real, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.key")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err := OpenEncrypted(filepath.Join(dir, "s.db"), link)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlinked key accepted: %v", err)
	}
}
