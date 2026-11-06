package claudejson

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readKeys(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCreateProfileCopiesOnlyAllowedKeys(t *testing.T) {
	d := t.TempDir()
	primary, dest := filepath.Join(d, "p.json"), filepath.Join(d, "d.json")
	write(t, primary, `{"mcpServers":{"ctx":{"command":"x"}},"projects":{"/a":{}},"oauthAccount":{"email":"e"},"userID":"u","cachedUsageUtilization":{}}`)
	if err := CreateProfile(primary, dest); err != nil {
		t.Fatal(err)
	}
	m := readKeys(t, dest)
	for _, k := range []string{"oauthAccount", "userID", "cachedUsageUtilization"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s must not be copied", k)
		}
	}
	for _, k := range []string{"mcpServers", "projects", "hasCompletedOnboarding"} {
		if _, ok := m[k]; !ok {
			t.Errorf("%s missing", k)
		}
	}
	info, _ := os.Stat(dest)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("perm %v", info.Mode().Perm())
	}
	if err := CreateProfile(primary, dest); err == nil {
		t.Error("second create must fail")
	}
}

func TestCreateProfileMissingPrimary(t *testing.T) {
	d := t.TempDir()
	dest := filepath.Join(d, "d.json")
	if err := CreateProfile(filepath.Join(d, "none.json"), dest); err != nil {
		t.Fatal(err)
	}
	if _, ok := readKeys(t, dest)["hasCompletedOnboarding"]; !ok {
		t.Fatal("hasCompletedOnboarding missing")
	}
}

func TestSyncMCPKeepsOtherKeys(t *testing.T) {
	d := t.TempDir()
	primary, dest := filepath.Join(d, "p.json"), filepath.Join(d, "d.json")
	write(t, primary, `{"mcpServers":{"new":{}}}`)
	write(t, dest, `{"mcpServers":{"old":{}},"oauthAccount":{"email":"e"}}`)
	if err := SyncMCP(primary, dest); err != nil {
		t.Fatal(err)
	}
	m := readKeys(t, dest)
	if s := string(m["mcpServers"]); !strings.Contains(s, "new") || strings.Contains(s, "old") {
		t.Fatalf("mcpServers = %s", s)
	}
	if _, ok := m["oauthAccount"]; !ok {
		t.Fatal("oauthAccount must be kept")
	}
}
