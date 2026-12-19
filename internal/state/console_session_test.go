package state

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConsoleSessionEncryptedStorage(t *testing.T) {
	const key = "private-console-test-key"
	const token = "private-browser-cookie-fixture"
	const origin = "https://console.test"
	dir := t.TempDir()
	now := time.Now()
	s, err := Open(dir, Options{TTL: time.Minute, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err = s.BindConsoleKey(key); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReplaceConsoleSession(key, origin, "", token, time.Hour); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	if !s.ConsoleSessionValid(key, origin, token) || s.ConsoleSessionValid("other-key", origin, token) {
		t.Fatal("session lifetime or key binding was not preserved")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "responses.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{key, token, consoleDigest(origin, token), `"key_version"`} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("console credential or record found in plaintext")
		}
	}
}
