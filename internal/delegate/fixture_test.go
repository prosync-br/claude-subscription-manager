package delegate

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/fakeclaude"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
	"claude-subscription-manager/internal/runner"
)

var testNow = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

const (
	workerOK = `{"feito":true,"resumo":"criei b.txt","duvidas":[]}`
	approve  = `{"aprovado":true,"problemas":[]}`
)

type fixture struct {
	t    *testing.T
	home string
	repo string
	fake string
	bin  string
	r    runner.Runner
}

func mustWrite(t *testing.T, path, s string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), perm); err != nil {
		t.Fatal(err)
	}
}

// newFixture: home with principal + conta2 (equal, fresh usage), a git repo
// with one commit, and the fake claude.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	home := t.TempDir()
	f := &fixture{t: t, home: home, repo: filepath.Join(home, "repo"), fake: filepath.Join(home, "fake"),
		bin: filepath.Join(home, "claude")}
	mustWrite(t, f.bin, fakeclaude.Script, 0o755)
	if err := os.MkdirAll(f.fake, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CSM_FAKE_DIR", f.fake)
	p := paths.Paths{Home: home}
	reg := registry.Default()
	if err := reg.Add("conta2"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.ProfileDir("conta2"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.r = runner.Runner{P: p, Reg: reg, ClaudeBin: f.bin, Cwd: f.repo, Out: io.Discard,
		Now: func() time.Time { return testNow }, Notify: func(string, string) {}, Prompt: func(string) bool { return false }}
	f.usage("principal", 10, 0, 144*time.Hour)
	f.usage("conta2", 10, 0, 144*time.Hour)
	mustWrite(t, filepath.Join(f.repo, "a.txt"), "a\n", 0o644)
	f.git("init", "-q")
	f.git("add", "a.txt")
	f.git("commit", "-qm", "init")
	return f
}

func (f *fixture) usage(name string, five, seven float64, weekly time.Duration) {
	json := fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q},"seven_day":{"utilization":%v,"resets_at":%q}}}}`,
		testNow.UnixMilli(), five, testNow.Add(3*time.Hour).Format(time.RFC3339), seven, testNow.Add(weekly).Format(time.RFC3339))
	mustWrite(f.t, f.r.P.ConfigJSON(name, f.r.Reg.IsPrimary(name)), json, 0o600)
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = f.repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// reply sets the structured output of the fake's n-th call.
func (f *fixture) reply(n int, structured string) {
	mustWrite(f.t, filepath.Join(f.fake, fmt.Sprintf("%d.json", n)), fakeclaude.Reply(structured), 0o600)
}

// script runs sh in the project folder at the fake's n-th call.
func (f *fixture) script(n int, sh string) {
	mustWrite(f.t, filepath.Join(f.fake, fmt.Sprintf("%d.sh", n)), sh, 0o600)
}

// limit makes the fake's n-th call end on the usage limit.
func (f *fixture) limit(n int) {
	mustWrite(f.t, filepath.Join(f.fake, fmt.Sprintf("%d.limit", n)), "", 0o600)
}

// calls is one "config-dir|args" line per claude call.
func (f *fixture) calls() []string {
	b, _ := os.ReadFile(filepath.Join(f.fake, "log"))
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (f *fixture) deps() Deps {
	return Deps{R: f.r, Bin: f.bin, Log: io.Discard, Stats: filepath.Join(f.home, "stats.jsonl"), TaskID: "t1"}
}

func (f *fixture) acct(name string) string {
	if f.r.Reg.IsPrimary(name) {
		return "primary"
	}
	return f.r.P.ProfileDir(name)
}
