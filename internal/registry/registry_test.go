package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingReturnsDefault(t *testing.T) {
	r, err := Load(filepath.Join(t.TempDir(), "csm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Primary != "principal" || r.WarnThreshold != 95 || r.PollSeconds != 30 || len(r.Profiles) != 0 {
		t.Fatalf("unexpected default: %+v", r)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "csm.json")
	r := Default()
	if err := r.Add("conta2"); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, r); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v", info.Mode().Perm())
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Has("conta2") {
		t.Fatal("conta2 missing after reload")
	}
}

func TestAddRejects(t *testing.T) {
	r := Default()
	for _, bad := range []string{"", "a b", "../x", "-x", "principal", strings.Repeat("a", 33)} {
		if err := r.Add(bad); err == nil {
			t.Errorf("Add(%q) should fail", bad)
		}
	}
	if err := r.Add("ok-1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Add("ok-1"); err == nil {
		t.Error("duplicate must fail")
	}
}

func TestRemove(t *testing.T) {
	r := Default()
	_ = r.Add("a")
	_ = r.Add("b")
	if err := r.Remove("principal"); err == nil {
		t.Fatal("removing primary must fail")
	}
	if err := r.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if r.Has("a") || !r.Has("b") {
		t.Fatalf("got %v", r.Profiles)
	}
	if err := r.Remove("zzz"); err == nil {
		t.Fatal("removing unknown must fail")
	}
	if got := r.All(); len(got) != 2 || got[0] != "principal" || got[1] != "b" {
		t.Fatalf("All() = %v", got)
	}
}

func TestAddAcceptsUppercaseAndRejectsCaseDuplicate(t *testing.T) {
	r := Default()
	if err := r.Add("claudeADM"); err != nil {
		t.Fatal(err)
	}
	// macOS disks ignore case, so both names would share one folder.
	for _, dup := range []string{"claudeadm", "CLAUDEADM", "Principal"} {
		if err := r.Add(dup); err == nil {
			t.Errorf("Add(%q) should fail", dup)
		}
	}
}

func TestRotationDefaultsOnForOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "csm.json")
	old := `{"version":1,"primary":"principal","profiles":["conta2"],"warnThreshold":95,"pollSeconds":30}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Rotates("principal") || !r.Rotates("conta2") {
		t.Fatalf("got %+v", r)
	}
}

func TestSetRotationPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "csm.json")
	r := Default()
	_ = r.Add("adm")
	if err := r.SetRotation("adm", false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetRotation("adm", false); err != nil { // idempotent
		t.Fatal(err)
	}
	if err := Save(path, r); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rotates("adm") || !got.Rotates("principal") || len(got.NoRotation) != 1 {
		t.Fatalf("got %+v", got)
	}
	if err := got.SetRotation("adm", true); err != nil {
		t.Fatal(err)
	}
	if !got.Rotates("adm") || len(got.NoRotation) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestSetRotationWorksOnPrimaryAndRejectsUnknown(t *testing.T) {
	r := Default()
	if err := r.SetRotation("principal", false); err != nil {
		t.Fatal(err)
	}
	if r.Rotates("principal") {
		t.Fatal("primary should be off")
	}
	if err := r.SetRotation("zzz", false); err == nil {
		t.Fatal("unknown profile must fail")
	}
}

func TestRemoveClearsRotationFlag(t *testing.T) {
	r := Default()
	_ = r.Add("adm")
	_ = r.SetRotation("adm", false)
	if err := r.Remove("adm"); err != nil {
		t.Fatal(err)
	}
	if len(r.NoRotation) != 0 {
		t.Fatalf("got %v", r.NoRotation)
	}
}

func TestModeDefaultsAndValidation(t *testing.T) {
	r := Default()
	if r.ModeOrDefault() != ModeRotation || r.Brake() != 85 || !r.ContextModeRequired() {
		t.Fatalf("defaults: %q %v %v", r.ModeOrDefault(), r.Brake(), r.ContextModeRequired())
	}
	if err := ValidMode(ModeBalance); err != nil {
		t.Fatal(err)
	}
	if err := ValidMode("turbo"); err == nil {
		t.Fatal("turbo must fail")
	}
}

func TestNewFieldsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "csm.json")
	r := Default()
	r.Mode = ModeBalance
	r.BrakePct = 70
	off := false
	r.RequireContextMode = &off
	r.AllowUnsafeDelegation = true
	if err := Save(path, r); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ModeOrDefault() != ModeBalance || got.Brake() != 70 || got.ContextModeRequired() || !got.AllowUnsafeDelegation {
		t.Fatalf("%+v", got)
	}
}

func TestLoadRejectsUnknownMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "csm.json")
	if err := os.WriteFile(path, []byte(`{"mode":"turbo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "turbo") {
		t.Fatalf("err %v", err)
	}
}

// A profile name becomes a folder under ~/.claude-profiles: a csm.json edited
// by hand (or by something else) must not point csm at other folders.
func TestLoadRejectsBadProfileNames(t *testing.T) {
	for _, js := range []string{`{"profiles":["../fora"]}`, `{"primary":"../x"}`, `{"profiles":[""]}`, `{"primary":""}`} {
		path := filepath.Join(t.TempDir(), "csm.json")
		if err := os.WriteFile(path, []byte(js), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "csm.json inválido") {
			t.Errorf("%s: err %v", js, err)
		}
	}
	path := filepath.Join(t.TempDir(), "csm.json")
	if err := os.WriteFile(path, []byte(`{"primary":"principal","profiles":["conta2","claudeADM","lucaoADM"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
}
