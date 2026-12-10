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

func TestCopyTrustAddsFolderKeepingEverythingElse(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	write(t, src, `{"projects":{"/w":{"hasTrustDialogAccepted":true,"secret":1},"/other":{"hasTrustDialogAccepted":true}}}`)
	write(t, dst, `{"oauthAccount":{"id":"keep"},"projects":{"/w":{"allowedTools":["x"]},"/z":{"a":1}}}`)
	if err := CopyTrust(src, dst, "/w"); err != nil {
		t.Fatal(err)
	}
	var got struct {
		OauthAccount map[string]string         `json:"oauthAccount"`
		Projects     map[string]map[string]any `json:"projects"`
	}
	b, _ := os.ReadFile(dst)
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	w := got.Projects["/w"]
	if w["hasTrustDialogAccepted"] != true || w["allowedTools"] == nil || w["secret"] != nil {
		t.Fatalf("got %v", w)
	}
	if got.OauthAccount["id"] != "keep" || got.Projects["/z"] == nil || got.Projects["/other"] != nil {
		t.Fatalf("got %s", b)
	}
}

func TestCopyTrustCreatesProjectEntry(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "src.json"), filepath.Join(dir, "dst.json")
	write(t, src, `{"projects":{"/w":{"hasTrustDialogAccepted":true}}}`)
	write(t, dst, `{}`)
	if err := CopyTrust(src, dst, "/w"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dst)
	if !strings.Contains(string(b), "hasTrustDialogAccepted") {
		t.Fatalf("got %s", b)
	}
}

func TestCopyTrustLeavesFileAloneWhenNothingToDo(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "dst.json")
	cases := map[string][2]string{
		"source does not trust": {`{"projects":{"/w":{}}}`, `{"a":1}`},
		"source has no entry":   {`{}`, `{"a":1}`},
		"already trusted":       {`{"projects":{"/w":{"hasTrustDialogAccepted":true}}}`, `{"projects":{"/w":{"hasTrustDialogAccepted":true}}}`},
	}
	for name, c := range cases {
		src := filepath.Join(dir, "src.json")
		write(t, src, c[0])
		write(t, dst, c[1])
		if err := CopyTrust(src, dst, "/w"); err != nil {
			t.Fatal(name, err)
		}
		if b, _ := os.ReadFile(dst); string(b) != c[1] {
			t.Errorf("%s: rewrote file: %s", name, b)
		}
	}
}

func TestAccount(t *testing.T) {
	p := filepath.Join(t.TempDir(), ".claude.json")
	if a, o := Account(p); a != "" || o != "" {
		t.Fatalf("missing file: %q %q", a, o)
	}
	if err := os.WriteFile(p, []byte(`{"oauthAccount":{"accountUuid":"acc","organizationUuid":"org"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if a, o := Account(p); a != "acc" || o != "org" {
		t.Fatalf("got %q %q", a, o)
	}
}
