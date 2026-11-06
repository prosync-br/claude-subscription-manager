package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestKeychainService(t *testing.T) {
	if got := KeychainService("/x", true); got != "Claude Code-credentials" {
		t.Fatalf("primary: %q", got)
	}
	dir := "/Users/u/.claude-profiles/conta2"
	sum := sha256.Sum256([]byte(dir))
	want := "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
	if got := KeychainService(dir, false); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestKeychainNeverAsksForSecret(t *testing.T) {
	var calls [][]string
	k := Keychain{Run: func(a ...string) error { calls = append(calls, a); return nil }}
	if !k.LoggedIn("/d", false) {
		t.Fatal("expected logged in")
	}
	if err := k.Delete("/d", false); err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		for _, a := range c {
			if a == "-w" || a == "-g" {
				t.Fatalf("secret flag used: %v", c)
			}
		}
	}
	if last := calls[len(calls)-1]; last[0] != "delete-generic-password" {
		t.Fatalf("got %v", last)
	}
	if err := k.Delete("/d", true); err == nil {
		t.Fatal("deleting primary login must fail")
	}
}

func TestFileStore(t *testing.T) {
	d := t.TempDir()
	f := File{}
	if f.LoggedIn(d, false) {
		t.Fatal("should not be logged in")
	}
	if err := os.WriteFile(filepath.Join(d, ".credentials.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !f.LoggedIn(d, false) {
		t.Fatal("should be logged in")
	}
	if err := f.Delete(d, false); err != nil {
		t.Fatal(err)
	}
	if f.LoggedIn(d, false) {
		t.Fatal("should be logged out")
	}
	if err := f.Delete(d, false); err != nil {
		t.Fatal("second delete must be a no-op")
	}
	if err := f.Delete(d, true); err == nil {
		t.Fatal("deleting primary login must fail")
	}
}
