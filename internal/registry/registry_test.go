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
	for _, bad := range []string{"", "Conta", "a b", "../x", "-x", "principal", strings.Repeat("a", 33)} {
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
