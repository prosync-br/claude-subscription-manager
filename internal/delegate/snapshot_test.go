package delegate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotsSeeOnlyNewChangesAndLeaveUserStateAlone(t *testing.T) {
	f := newFixture(t)
	// The user's own work: one staged change, one untracked file.
	mustWrite(t, filepath.Join(f.repo, "a.txt"), "a mudado\n", 0o644)
	f.git("add", "a.txt")
	mustWrite(t, filepath.Join(f.repo, "rascunho.txt"), "x\n", 0o644)
	staged := f.git("diff", "--cached", "--name-only")

	if !IsRepo(f.repo) || IsRepo(t.TempDir()) {
		t.Fatal("IsRepo")
	}
	a, err := Tree(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(f.repo, "src", "b.txt"), "b\n", 0o644)
	mustWrite(t, filepath.Join(f.repo, "fora.txt"), "c\n", 0o644)
	b, err := Tree(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	names, err := Changed(f.repo, a, b)
	if err != nil || strings.Join(names, ",") != "fora.txt,src/b.txt" {
		t.Fatalf("changed %q %v", names, err)
	}
	diff, err := Diff(f.repo, a, b, []string{"src"})
	if err != nil || !strings.Contains(diff, "src/b.txt") || strings.Contains(diff, "fora.txt") {
		t.Fatalf("diff %q %v", diff, err)
	}
	if stat, err := DiffStat(f.repo, a, b, nil); err != nil || !strings.Contains(stat, "2 files changed") {
		t.Fatalf("stat %q %v", stat, err)
	}
	if got := f.git("diff", "--cached", "--name-only"); got != staged {
		t.Fatalf("user index changed: %q", got)
	}
	if got := f.git("stash", "list"); got != "" {
		t.Fatalf("stash %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.repo, "rascunho.txt")); err != nil {
		t.Fatal(err)
	}
}
