package profile

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"claude-subscription-manager/internal/paths"
)

type fakeCreds struct{ deleted []string }

func (f *fakeCreds) LoggedIn(string, bool) bool { return false }
func (f *fakeCreds) Delete(dir string, _ bool) error {
	f.deleted = append(f.deleted, dir)
	return nil
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (Manager, *fakeCreds) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	p := paths.Paths{Home: home}
	must(t, os.MkdirAll(filepath.Join(p.PrimaryDir(), "projects", "-x"), 0o755))
	must(t, os.MkdirAll(filepath.Join(p.PrimaryDir(), "rules"), 0o755))
	must(t, os.MkdirAll(filepath.Join(p.PrimaryDir(), "get-shit-done"), 0o755))
	must(t, os.WriteFile(filepath.Join(p.PrimaryDir(), "CLAUDE.md"), []byte("hi"), 0o644))
	must(t, os.WriteFile(filepath.Join(p.PrimaryDir(), ".credentials.json"), []byte("{}"), 0o600))
	must(t, os.WriteFile(filepath.Join(p.PrimaryDir(), "projects", "-x", "s.jsonl"), []byte("{}"), 0o644))
	must(t, os.WriteFile(p.PrimaryJSON(), []byte(`{"mcpServers":{},"oauthAccount":{}}`), 0o600))
	fc := &fakeCreds{}
	return Manager{P: p, Creds: fc}, fc
}

func isLinkTo(t *testing.T, link, target string) bool {
	t.Helper()
	got, err := os.Readlink(link)
	return err == nil && got == target
}

func TestCreateLinksExistingEntriesOnly(t *testing.T) {
	m, _ := setup(t)
	must(t, m.Create("conta2", []string{"get-shit-done", ".credentials.json", "../x"}))
	dir := m.P.ProfileDir("conta2")
	for _, e := range []string{"CLAUDE.md", "rules", "projects", "get-shit-done"} {
		if !isLinkTo(t, filepath.Join(dir, e), filepath.Join(m.P.PrimaryDir(), e)) {
			t.Errorf("%s not linked", e)
		}
	}
	for _, e := range []string{"plugins", ".credentials.json"} {
		if _, err := os.Lstat(filepath.Join(dir, e)); err == nil {
			t.Errorf("%s must not exist in profile", e)
		}
	}
	info, err := os.Stat(dir)
	must(t, err)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("perm %v", info.Mode().Perm())
	}
	if _, err := os.Stat(m.P.ProfileJSON("conta2")); err != nil {
		t.Error(".claude.json not created")
	}
	if err := m.Create("conta2", nil); err == nil {
		t.Error("duplicate create must fail")
	}
	if err := m.Create("../evil", nil); err == nil {
		t.Error("bad name must fail")
	}
}

func TestLinkRepairsAndReportsConflicts(t *testing.T) {
	m, _ := setup(t)
	must(t, m.Create("conta2", nil))
	dir := m.P.ProfileDir("conta2")
	must(t, os.Remove(filepath.Join(dir, "CLAUDE.md")))
	must(t, os.Symlink("/nowhere", filepath.Join(dir, "CLAUDE.md")))
	must(t, os.Remove(filepath.Join(dir, "rules")))
	must(t, os.Mkdir(filepath.Join(dir, "rules"), 0o700))
	res, err := m.Link("conta2", nil)
	must(t, err)
	if !reflect.DeepEqual(res.Created, []string{"CLAUDE.md"}) || !reflect.DeepEqual(res.Conflicts, []string{"rules"}) {
		t.Fatalf("got %+v", res)
	}
}

func TestBroken(t *testing.T) {
	m, _ := setup(t)
	must(t, m.Create("conta2", nil))
	must(t, os.RemoveAll(filepath.Join(m.P.PrimaryDir(), "rules")))
	if got := m.Broken("conta2", nil); !reflect.DeepEqual(got, []string{"rules"}) {
		t.Fatalf("got %v", got)
	}
}

func TestDeleteKeepsPrimaryIntact(t *testing.T) {
	m, fc := setup(t)
	must(t, m.Create("conta2", nil))
	must(t, os.WriteFile(filepath.Join(m.P.ProfileDir("conta2"), "own.txt"), []byte("x"), 0o600))
	must(t, m.Delete("conta2"))
	if _, err := os.Lstat(m.P.ProfileDir("conta2")); err == nil {
		t.Fatal("profile dir still exists")
	}
	for _, f := range []string{"CLAUDE.md", "projects/-x/s.jsonl", "rules"} {
		if _, err := os.Stat(filepath.Join(m.P.PrimaryDir(), f)); err != nil {
			t.Errorf("primary %s was touched: %v", f, err)
		}
	}
	if !reflect.DeepEqual(fc.deleted, []string{m.P.ProfileDir("conta2")}) {
		t.Fatalf("creds deleted for %v", fc.deleted)
	}
}

func TestDeleteRefusesSymlinkedDirAndTraversal(t *testing.T) {
	m, _ := setup(t)
	outside := filepath.Join(m.P.Home, "outside")
	must(t, os.MkdirAll(outside, 0o755))
	must(t, os.MkdirAll(m.P.ProfilesRoot(), 0o700))
	must(t, os.Symlink(outside, m.P.ProfileDir("evil")))
	if err := m.Delete("evil"); err == nil {
		t.Fatal("symlinked profile dir must be refused")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("outside dir was removed")
	}
	if err := m.Delete("../outside"); err == nil {
		t.Fatal("traversal must be refused")
	}
}
