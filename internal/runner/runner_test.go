package runner

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
)

const fakeClaude = `#!/bin/sh
echo "${CLAUDE_CONFIG_DIR:-primary} $*" >> "$CSM_TEST_LOG"
prev=""
for a in "$@"; do
  if [ "$prev" = "--session-id" ] || [ "$prev" = "--resume" ]; then mkdir -p "$CSM_TEST_PROJ"; echo x >> "$CSM_TEST_PROJ/$a.jsonl"; fi
  prev="$a"
done
if [ -n "$CSM_TEST_OTHER" ]; then sleep 0.05; echo x >> "$CSM_TEST_PROJ/$CSM_TEST_OTHER.jsonl"; fi
if [ -n "$CSM_TEST_SLEEP" ]; then sleep "$CSM_TEST_SLEEP"; fi
if [ -z "$CLAUDE_CONFIG_DIR" ] && [ -n "$CSM_TEST_RAISE" ]; then cp "$CSM_TEST_RAISE" "$CSM_TEST_PRIMARY_JSON"; fi
exit 3
`

var now = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func usageJSON(pct float64) string {
	reset := now.Add(3 * time.Hour).Format(time.RFC3339)
	return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":1,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q},"seven_day":{"utilization":0,"resets_at":%q}}}}`, pct, reset, reset)
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTestRunner(t *testing.T) (Runner, string) {
	home := t.TempDir()
	p := paths.Paths{Home: home}
	reg := registry.Default()
	if err := reg.Add("conta2"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.ProfileDir("conta2"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "fakeclaude")
	if err := os.WriteFile(bin, []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, "log")
	t.Setenv("CSM_TEST_LOG", log)
	t.Setenv("CSM_TEST_PRIMARY_JSON", p.PrimaryJSON())
	t.Setenv("CSM_TEST_RAISE", "")
	t.Setenv("CSM_TEST_SLEEP", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "/must/be/removed")
	t.Setenv("CSM_TEST_OTHER", "")
	t.Setenv("CSM_TEST_PROJ", filepath.Join(p.PrimaryDir(), "projects", "-work-proj"))
	r := Runner{
		Cwd: "/work/proj",
		P: p, Reg: reg, ClaudeBin: bin,
		Notify: func(string, string) {},
		Prompt: func(string) bool { return true },
		Now:    func() time.Time { return now },
		Out:    io.Discard,
		Poll:   20 * time.Millisecond,
	}
	return r, log
}

func readLog(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		out = append(out, strings.TrimSpace(l))
	}
	return out
}

func TestAutoSwitchesAndContinues(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	var asked string
	r.Prompt = func(q string) bool { asked = q; return true }

	// Another terminal keeps writing a different session in the same folder.
	t.Setenv("CSM_TEST_OTHER", "99999999-9999-4999-8999-999999999999")

	code, err := r.Auto([]string{"--model", "opus", "--dangerously-skip-permissions"})
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	got := readLog(t, log)
	m := regexp.MustCompile(`^primary --session-id ([0-9a-f-]{36}) --model opus --dangerously-skip-permissions$`).FindStringSubmatch(got[0])
	if m == nil {
		t.Fatalf("first launch %q", got[0])
	}
	want := r.P.ProfileDir("conta2") + " --resume " + m[1] + " --model opus --dangerously-skip-permissions"
	if len(got) != 2 || got[1] != want {
		t.Fatalf("got %q want second %q", got, want)
	}
	if !strings.Contains(asked, "conta2") {
		t.Fatalf("prompt %q", asked)
	}
}

func TestAutoContinueLocksSessionAtStart(t *testing.T) {
	r, log := newTestRunner(t)
	proj := os.Getenv("CSM_TEST_PROJ")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	mine := "11111111-1111-4111-8111-111111111111"
	writeFile(t, filepath.Join(proj, mine+".jsonl"), "x")
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	t.Setenv("CSM_TEST_OTHER", "99999999-9999-4999-8999-999999999999") // becomes newest during the run

	if _, err := r.Auto([]string{"--continue"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"primary --resume " + mine, r.P.ProfileDir("conta2") + " --resume " + mine}
	if got := readLog(t, log); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestAutoPickerWhenSessionUnknown(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	var out bytes.Buffer
	r.Out = &out
	if _, err := r.Auto([]string{"--resume"}); err != nil { // picker: csm cannot know the choice
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 2 || got[1] != r.P.ProfileDir("conta2")+" --resume" {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(out.String(), "escolha na lista") {
		t.Fatalf("out %q", out.String())
	}
}

func TestAutoStartsOnLowest(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(80))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(5))
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], r.P.ProfileDir("conta2")+" --session-id ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoDeclineStops(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	r.Prompt = func(string) bool { return false }
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

func TestAutoNoCandidateShowsReset(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(99))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	var out bytes.Buffer
	r.Out = &out
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Próximo reset") {
		t.Fatalf("out %q", out.String())
	}
}

func TestLaunchWarnsOnce(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(97))
	t.Setenv("CSM_TEST_SLEEP", "0.3")
	var n int32
	r.Notify = func(string, string) { atomic.AddInt32(&n, 1) }
	if _, err := r.Launch("principal", nil); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("notified %d times", got)
	}
}

func TestLaunchUnknownProfile(t *testing.T) {
	r, _ := newTestRunner(t)
	if _, err := r.Launch("nope", nil); err == nil {
		t.Fatal("expected error")
	}
}

func freshJSON(pct float64) string {
	reset := now.Add(3 * time.Hour).Format(time.RFC3339)
	return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q}}}}`, now.UnixMilli(), pct, reset)
}

func TestAutoRefreshesStaleBeforeChoosing(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(90)) // stale (fetched 1970)
	var mu sync.Mutex
	refreshed := map[string]bool{}
	r.Refresh = func(name string) error {
		mu.Lock()
		refreshed[name] = true
		mu.Unlock()
		pct := map[string]float64{"principal": 50, "conta2": 5}[name]
		writeFile(t, r.P.ConfigJSON(name, r.Reg.IsPrimary(name)), freshJSON(pct))
		return nil
	}
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if !refreshed["principal"] || !refreshed["conta2"] {
		t.Fatalf("refreshed %v", refreshed)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], r.P.ProfileDir("conta2")+" --session-id ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoSkipsRefreshWhenFreshOrLoggedOut(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	calls := 0
	r.Refresh = func(string) error { calls++; return nil }
	r.LoggedIn = func(name string) bool { return name != "conta2" } // conta2 stale but logged out
	r.Prompt = func(string) bool { return false }
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("refresh called %d times", calls)
	}
}

func TestAutoRefreshesTargetBeforeSwitch(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, freshJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	r.Refresh = func(name string) error { // real data: conta2 is actually full
		writeFile(t, r.P.ConfigJSON(name, r.Reg.IsPrimary(name)), freshJSON(99))
		return nil
	}
	asked := false
	r.Prompt = func(string) bool { asked = true; return true }
	var out bytes.Buffer
	r.Out = &out
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if asked || len(readLog(t, log)) != 1 || !strings.Contains(out.String(), "Próximo reset") {
		t.Fatalf("asked=%v log=%q out=%q", asked, readLog(t, log), out.String())
	}
}

