// Package credentials checks whether a profile is logged in and removes a
// removed profile's login. It never reads, prints or copies a secret.
package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

var errPrimary = errors.New("recusado: o login do perfil principal nunca é removido")

type Store interface {
	LoggedIn(configDir string, primary bool) bool
	Delete(configDir string, primary bool) error
}

func ForOS() Store {
	if runtime.GOOS == "darwin" {
		return Keychain{Run: runSecurity}
	}
	return File{}
}

// KeychainService mirrors Claude Code's macOS Keychain item name: default
// dir → "Claude Code-credentials"; custom CLAUDE_CONFIG_DIR → suffix of the
// first 8 hex chars of sha256(dir). Verified in plan Task 1.
func KeychainService(configDir string, primary bool) string {
	const base = "Claude Code-credentials"
	if primary {
		return base
	}
	sum := sha256.Sum256([]byte(configDir))
	return base + "-" + hex.EncodeToString(sum[:])[:8]
}

type Keychain struct {
	Run func(args ...string) error
}

func runSecurity(args ...string) error {
	return exec.Command("security", args...).Run() // stdout/stderr discarded
}

// LoggedIn checks the item exists; -w/-g are never passed, so no secret is read.
func (k Keychain) LoggedIn(dir string, primary bool) bool {
	return k.Run("find-generic-password", "-s", KeychainService(dir, primary)) == nil
}

func (k Keychain) Delete(dir string, primary bool) error {
	if primary {
		return errPrimary
	}
	if !k.LoggedIn(dir, false) {
		return nil
	}
	return k.Run("delete-generic-password", "-s", KeychainService(dir, false))
}

// File is the Linux store: <config dir>/.credentials.json.
type File struct{}

func (File) path(dir string) string { return filepath.Join(dir, ".credentials.json") }

func (f File) LoggedIn(dir string, _ bool) bool {
	_, err := os.Stat(f.path(dir))
	return err == nil
}

func (f File) Delete(dir string, primary bool) error {
	if primary {
		return errPrimary
	}
	err := os.Remove(f.path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
