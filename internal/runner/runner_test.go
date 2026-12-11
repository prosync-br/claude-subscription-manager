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
	"claude-subscription-manager/internal/runs"
	"claude-subscription-manager/internal/usage"
)

const fakeClaude = `#!/bin/sh
out=""; settings=""; sid=""; prev=""
for a in "$@"; do
  if [ "$prev" = "--settings" ]; then settings="$a"; prev=""; continue; fi
  if [ "$prev" = "--append-system-prompt" ]; then printf '%s' "$a" > "$CSM_TEST_LOG.asp"; prev=""; continue; fi
  if [ "$a" = "--settings" ] || [ "$a" = "--append-system-prompt" ]; then prev="$a"; continue; fi
  out="$out $a"
  if [ "$prev" = "--session-id" ] || [ "$prev" = "--resume" ]; then sid="$a"; mkdir -p "$CSM_TEST_PROJ"; echo x >> "$CSM_TEST_PROJ/$a.jsonl"; fi
  prev="$a"
done
echo "${CLAUDE_CONFIG_DIR:-primary}$out" >> "$CSM_TEST_LOG"
if [ -n "$CSM_TEST_OTHER" ]; then sleep 0.05; echo x >> "$CSM_TEST_PROJ/$CSM_TEST_OTHER.jsonl"; fi
if [ -n "$CSM_TEST_SLEEP" ]; then sleep "$CSM_TEST_SLEEP"; fi
if [ -z "$CLAUDE_CONFIG_DIR" ] && [ -n "$CSM_TEST_RAISE" ]; then cp "$CSM_TEST_RAISE" "$CSM_TEST_PRIMARY_JSON"; fi
if [ -n "$CSM_SWITCH" ] && [ "$CSM_TEST_SWITCH_ON" = "${CLAUDE_CONFIG_DIR:-primary}" ]; then
  if [ -n "$CSM_TEST_HOOK_SID" ]; then
    marker=$(printf '%s' "$settings" | sed -n "s/.*'\(.*\)'.*/\1/p")
    printf '{"hook_event_name":"Stop","session_id":"%s","transcript_path":""}' "$CSM_TEST_HOOK_SID" > "$marker"
    sleep 0.1
  fi
  printf '%s' "$CSM_TEST_SWITCH_TO" > "$CSM_SWITCH"
  trap 'kill $! 2>/dev/null; exit 143' TERM
  sleep "${CSM_TEST_STAY:-5}" & wait $!
fi
if [ -n "$settings" ] && { [ "$CSM_TEST_LIMIT_ON" = all ] || [ "$CSM_TEST_LIMIT_ON" = "${CLAUDE_CONFIG_DIR:-primary}" ]; }; then
  marker=$(printf '%s' "$settings" | sed -n "s/.*'\(.*\)'.*/\1/p")
  printf '{"hook_event_name":"%s","session_id":"%s","transcript_path":"%s","error":"rate_limit"}' "${CSM_TEST_EVENT:-StopFailure}" "${CSM_TEST_HOOK_SID:-$sid}" "$CSM_TEST_TRANSCRIPT" > "$marker"
  trap 'kill $! 2>/dev/null; exit 143' TERM
  sleep "${CSM_TEST_STAY:-5}" & wait $!
fi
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
	t.Setenv("CSM_TEST_LIMIT_ON", "")
	t.Setenv("CSM_TEST_SWITCH_ON", "")
	t.Setenv("CSM_TEST_SWITCH_TO", "")
	t.Setenv("CSM_SWITCH", "/must/be/replaced")
	t.Setenv("CSM_TEST_STAY", "")
	t.Setenv("CSM_TEST_HOOK_SID", "")
	t.Setenv("CSM_TEST_EVENT", "")
	t.Setenv("CSM_TEST_TRANSCRIPT", "")
	t.Setenv("CSM_TEST_PROJ", filepath.Join(p.PrimaryDir(), "projects", "-work-proj"))
	r := Runner{
		Cwd: "/work/proj",
		P:   p, Reg: reg, ClaudeBin: bin,
		Notify: func(string, string) {},
		Prompt: func(string) bool { return true },
		Now:    func() time.Time { return now },
		Out:    io.Discard,
		Poll:   20 * time.Millisecond,

		LimitPoll: 10 * time.Millisecond,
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

func TestWarningOncePerWindowAcrossSessions(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(97))
	t.Setenv("CSM_TEST_SLEEP", "0.3")
	var n int32
	r.Notify = func(string, string) { atomic.AddInt32(&n, 1) }
	for i := 0; i < 3; i++ { // three sessions on the same account, same window
		if _, err := r.Launch("principal", nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("notified %d times across sessions, want 1", got)
	}
	// A new window (the 5h limit reset and filled again) warns again.
	later := now.Add(6 * time.Hour)
	r.Now = func() time.Time { return later }
	reset := later.Add(3 * time.Hour).Format(time.RFC3339)
	writeFile(t, r.P.PrimaryJSON(), fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":1,"utilization":{"five_hour":{"utilization":97,"resets_at":%q},"seven_day":{"utilization":0,"resets_at":%q}}}}`, reset, reset))
	if _, err := r.Launch("principal", nil); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&n); got != 2 {
		t.Fatalf("new window notified total %d, want 2", got)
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

// addProfile registers a profile with usage data and no rotation when off.
func addProfile(t *testing.T, r *Runner, name string, rotates bool, json string) {
	t.Helper()
	if err := r.Reg.Add(name); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(r.P.ProfileDir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.Reg.SetRotation(name, rotates); err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.P.ProfileJSON(name), json)
}

// weeklyJSON is usage with its own weekly reset, for ordering tests.
func weeklyJSON(pct float64, reset time.Duration) string {
	return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":1,"utilization":{"seven_day":{"utilization":%v,"resets_at":%q}}}}`,
		pct, now.Add(reset).Format(time.RFC3339))
}

// raisePrimary makes the fake Claude push the primary to pct when it runs there.
func raisePrimary(t *testing.T, r Runner, pct float64) {
	t.Helper()
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(pct))
	t.Setenv("CSM_TEST_RAISE", raise)
}

func TestAutoNeverOpensAccountWithoutRotation(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(50))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(60))
	addProfile(t, &r, "adm", false, usageJSON(0))
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "primary ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoNeverSwitchesToAccountWithoutRotation(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	addProfile(t, &r, "adm", false, usageJSON(0))
	raisePrimary(t, r, 97)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], r.P.ProfileDir("conta2")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoDoesNotRefreshAccountWithoutRotation(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(20))
	addProfile(t, &r, "adm", false, usageJSON(0)) // stale
	var refreshed []string
	r.Refresh = func(n string) error { refreshed = append(refreshed, n); return nil }
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if len(refreshed) != 0 {
		t.Fatalf("refreshed %v", refreshed)
	}
}

func TestAutoStartsOnSoonestWeeklyReset(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), weeklyJSON(5, 120*time.Hour))
	writeFile(t, r.P.ProfileJSON("conta2"), weeklyJSON(60, 24*time.Hour))
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], r.P.ProfileDir("conta2")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoSwitchFollowsSoonestWeeklyReset(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), weeklyJSON(10, time.Hour))
	writeFile(t, r.P.ProfileJSON("conta2"), weeklyJSON(5, 120*time.Hour))
	addProfile(t, &r, "conta3", true, weeklyJSON(70, 24*time.Hour))
	raisePrimary(t, r, 97)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], r.P.ProfileDir("conta3")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoAllAtLimitDoesNotLaunch(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(99))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(98))
	var out bytes.Buffer
	r.Out = &out
	code, err := r.Auto(nil)
	if err != nil || code != 1 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("claude was launched: %q", readLog(t, log))
	}
	if !strings.Contains(out.String(), "Próximo reset") {
		t.Fatalf("out %q", out.String())
	}
}

func TestAutoResetMessageNamesEligibleAccountOnly(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), weeklyJSON(99, 48*time.Hour))
	writeFile(t, r.P.ProfileJSON("conta2"), weeklyJSON(98, 24*time.Hour))
	addProfile(t, &r, "adm", false, weeklyJSON(99, time.Hour)) // resets first, not eligible
	var out bytes.Buffer
	r.Out = &out
	if code, err := r.Auto(nil); err != nil || code != 1 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	want := "conta2 em " + now.Add(24*time.Hour).Local().Format("02/01 15:04")
	if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "adm") {
		t.Fatalf("out %q want %q", out.String(), want)
	}
}

func TestAutoPrefersUnknownOverAccountAtLimit(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(99)) // conta2 has no data
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], r.P.ProfileDir("conta2")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoEmptyPoolIsAnError(t *testing.T) {
	r, _ := newTestRunner(t)
	for _, n := range []string{"principal", "conta2"} {
		if err := r.Reg.SetRotation(n, false); err != nil {
			t.Fatal(err)
		}
	}
	code, err := r.Auto(nil)
	if err == nil || code != 1 || !strings.Contains(err.Error(), "csm rodizio") {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestUseOpensAccountWithoutRotationAndSwitchesToRotating(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	addProfile(t, &r, "adm", false, usageJSON(97))
	addProfile(t, &r, "outra", false, usageJSON(0))
	if _, err := r.Use("adm", []string{"--model", "opus"}); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[0], r.P.ProfileDir("adm")+" --session-id ") {
		t.Fatalf("got %q", got)
	}
	if !strings.HasPrefix(got[1], "primary --resume ") || !strings.HasSuffix(got[1], " --model opus") {
		t.Fatalf("got %q", got)
	}
}

func TestUseCanReturnToFirstAccountButNotOtherWithoutRotation(t *testing.T) {
	r, log := newTestRunner(t)
	if err := r.Reg.Remove("conta2"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	addProfile(t, &r, "adm", false, usageJSON(97))
	addProfile(t, &r, "outra", false, usageJSON(0)) // lowest usage, never eligible
	raisePrimary(t, r, 97)
	r.Prompt = func(q string) bool {
		if strings.HasPrefix(q, "Conta adm") { // adm resets while the primary runs
			writeFile(t, r.P.ProfileJSON("adm"), usageJSON(10))
		}
		return true
	}
	if _, err := r.Use("adm", nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 3 ||
		!strings.HasPrefix(got[0], r.P.ProfileDir("adm")+" ") ||
		!strings.HasPrefix(got[1], "primary ") ||
		!strings.HasPrefix(got[2], r.P.ProfileDir("adm")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestUseAllAtLimitNamesSoonestEligible(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), weeklyJSON(99, 48*time.Hour))
	writeFile(t, r.P.ProfileJSON("conta2"), weeklyJSON(98, 24*time.Hour))
	addProfile(t, &r, "adm", false, weeklyJSON(97, 12*time.Hour))
	addProfile(t, &r, "outra", false, weeklyJSON(99, time.Hour))
	var out bytes.Buffer
	r.Out = &out
	if _, err := r.Use("adm", nil); err != nil {
		t.Fatal(err)
	}
	want := "adm em " + now.Add(12*time.Hour).Local().Format("02/01 15:04")
	if !strings.Contains(out.String(), want) || strings.Contains(out.String(), "outra") {
		t.Fatalf("out %q want %q", out.String(), want)
	}
}

func TestUsePassesThroughNonInteractiveArgs(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-v"}, {"--help"}, {"-h"}, {"-p", "oi"}, {"--model", "opus", "--print", "oi"}, {"mcp", "list"}} {
		r, log := newTestRunner(t)
		writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(99))
		writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
		asked := false
		r.Prompt = func(string) bool { asked = true; return true }
		if _, err := r.Use("conta2", args); err != nil {
			t.Fatal(err)
		}
		want := r.P.ProfileDir("conta2") + " " + strings.Join(args, " ")
		if got := readLog(t, log); len(got) != 1 || got[0] != want || asked {
			t.Fatalf("args %q: got %q asked=%v", args, got, asked)
		}
	}
}

func TestUseUnknownProfile(t *testing.T) {
	r, _ := newTestRunner(t)
	if _, err := r.Use("nope", nil); err == nil {
		t.Fatal("expected error")
	}
}

func noPrompt(t *testing.T) func(string) bool {
	return func(q string) bool { t.Errorf("unexpected prompt %q", q); return false }
}

func TestLimitSwitchesWithoutAskingAndContinues(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10)) // cache still looks fine
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	r.Prompt = noPrompt(t)
	code, err := r.Auto([]string{"--model", "opus"})
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	got := readLog(t, log)
	m := regexp.MustCompile(`^primary --session-id ([0-9a-f-]{36}) --model opus$`).FindStringSubmatch(got[0])
	if m == nil || len(got) != 2 {
		t.Fatalf("got %q", got)
	}
	if want := r.P.ProfileDir("conta2") + " --resume " + m[1] + " continue --model opus"; got[1] != want {
		t.Fatalf("got %q want %q", got[1], want)
	}
}

func TestLimitFollowsSessionReportedByHook(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	other := "22222222-2222-4222-8222-222222222222" // e.g. after /clear
	proj := os.Getenv("CSM_TEST_PROJ")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(proj, other+".jsonl"), "x")
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_HOOK_SID", other)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if want := r.P.ProfileDir("conta2") + " --resume " + other + " continue"; len(got) != 2 || got[1] != want {
		t.Fatalf("got %q", got)
	}
}

func TestLimitOnAccountWithoutRotationAsksAfterExit(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	addProfile(t, &r, "adm", false, usageJSON(10))
	t.Setenv("CSM_TEST_LIMIT_ON", r.P.ProfileDir("adm"))
	t.Setenv("CSM_TEST_STAY", "0.3") // user exits; csm must not close it
	var notes []string
	var mu sync.Mutex
	r.Notify = func(_, m string) { mu.Lock(); notes = append(notes, m); mu.Unlock() }
	var asked string
	r.Prompt = func(q string) bool { asked = q; return true }
	code, err := r.Use("adm", nil)
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if !strings.Contains(asked, "adm") || !strings.Contains(asked, "principal") {
		t.Fatalf("asked %q", asked)
	}
	if !strings.Contains(strings.Join(notes, " "), "/exit") {
		t.Fatalf("notes %q", notes)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], "primary --resume ") || !strings.HasSuffix(got[1], " continue") {
		t.Fatalf("got %q", got)
	}
}

func TestLimitDeclinedOnAccountWithoutRotationStops(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	addProfile(t, &r, "adm", false, usageJSON(10))
	t.Setenv("CSM_TEST_LIMIT_ON", r.P.ProfileDir("adm"))
	t.Setenv("CSM_TEST_STAY", "0.1")
	r.Prompt = func(string) bool { return false }
	if _, err := r.Use("adm", nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

func TestLimitWithNoAccountKeepsClaudeOpenAndNotifies(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(99))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_STAY", "0.3")
	var notes []string
	var mu sync.Mutex
	r.Notify = func(_, m string) { mu.Lock(); notes = append(notes, m); mu.Unlock() }
	r.Prompt = noPrompt(t)
	code, err := r.Auto(nil)
	if err != nil || code != 3 { // 143 would mean csm closed it
		t.Fatalf("code=%d err=%v", code, err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(strings.Join(notes, " "), "conta2") {
		t.Fatalf("notes %q", notes)
	}
}

func TestLimitDoesNotBounceBetweenAccountsThatHitIt(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10)) // caches stay stale, no refresh
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "all")
	t.Setenv("CSM_TEST_STAY", "0.3")
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 2 {
		t.Fatalf("got %q", got)
	}
}

func TestLimitConfirmsTargetBeforeClosing(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_STAY", "0.3")
	r.Refresh = func(name string) error { // real data: conta2 is actually full
		writeFile(t, r.P.ConfigJSON(name, r.Reg.IsPrimary(name)), freshJSON(99))
		return nil
	}
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

func TestUserSettingsFlagTurnsAutoSwitchOff(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	var out bytes.Buffer
	r.Out = &out
	if _, err := r.Auto([]string{"--settings", "{}"}); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(out.String(), "--settings") {
		t.Fatalf("out %q", out.String())
	}
}

func TestPickNextReturnsToAccountThatHitLimitOnlyAfterWaitAndRefresh(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(90))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(10))
	old := map[string]time.Time{"principal": now.Add(-11 * time.Minute)}
	recent := map[string]time.Time{"principal": now.Add(-time.Minute)}

	if _, _, ok := r.pickNext("principal", "conta2", old, io.Discard); ok {
		t.Fatal("no refresh: principal must stay out")
	}
	r.Refresh = func(name string) error { // refresh sees room (the week reset, or a limit it can't show)
		writeFile(t, r.P.ConfigJSON(name, r.Reg.IsPrimary(name)), freshJSON(0))
		return nil
	}
	if _, _, ok := r.pickNext("principal", "conta2", recent, io.Discard); ok {
		t.Fatal("just hit the limit: principal must stay out even if refresh sees room")
	}
	if _, n, ok := r.pickNext("principal", "conta2", old, io.Discard); !ok || n.Name != "principal" {
		t.Fatalf("got %v %v", n.Name, ok)
	}
}

func TestLimitDoesNotBounceWhenRefreshKeepsShowingRoom(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "all")
	t.Setenv("CSM_TEST_STAY", "0.3")
	r.Refresh = func(string) error { return nil } // e.g. a per-model limit the cache doesn't show
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 2 {
		t.Fatalf("got %q", got)
	}
}

func TestHookSettingsShape(t *testing.T) {
	got, err := hookSettings("/tmp/it's/m.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"StopFailure"`, `"matcher":"rate_limit"`, `"type":"command"`, `/tmp/it'\\''s/m.json`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestLimitMarkerIsCleanedUp(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(r.P.LimitDir()); len(ents) != 0 {
		t.Fatalf("left %v", ents)
	}
}

func TestSwitchCarriesFolderTrustToNextAccount(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), `{"projects":{"/work/proj":{"hasTrustDialogAccepted":true}},`+usageJSON(10)[1:])
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(r.P.ProfileJSON("conta2"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "hasTrustDialogAccepted") || !strings.Contains(string(b), "cachedUsageUtilization") {
		t.Fatalf("got %s", b)
	}
}

func TestGraceStopSwitchesAccount(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_EVENT", "Stop")
	t.Setenv("CSM_TEST_TRANSCRIPT", transcript(t, tPrompt, tGrace, tReply, tStopSummary))
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], r.P.ProfileDir("conta2")+" --resume ") || !strings.HasSuffix(got[1], " continue") {
		t.Fatalf("got %q", got)
	}
}

func TestNormalStopKeepsAccount(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_EVENT", "Stop")
	t.Setenv("CSM_TEST_TRANSCRIPT", transcript(t, tPrompt, tReply, tStopSummary))
	t.Setenv("CSM_TEST_STAY", "0.3")
	r.Prompt = noPrompt(t)
	code, err := r.Auto(nil)
	if err != nil || code != 3 { // 143 would mean csm closed it
		t.Fatalf("code=%d err=%v", code, err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

// clock is a test time csm reads while the fake Claude keeps running.
type clock struct{ ns atomic.Int64 }

func newClock(t time.Time) *clock { c := &clock{}; c.set(t); return c }
func (c *clock) now() time.Time   { return time.Unix(0, c.ns.Load()).UTC() }
func (c *clock) set(t time.Time)  { c.ns.Store(t.UnixNano()) }

func TestLimitWithNoAccountSwitchesWhenOneResets(t *testing.T) {
	for name, lines := range map[string][]string{
		"main turn": {tPrompt, tAPI429, tNotice, tDuration},
		// Seen on 2026-11-08: background agents hit the limit while the main
		// turn had ended normally, and Claude waited on its limit menu.
		"background agent": {tPrompt, tReply, tStopSummary, tDuration},
	} {
		t.Run(name, func(t *testing.T) { testSwitchWhenOneResets(t, lines) })
	}
}

func testSwitchWhenOneResets(t *testing.T, lines []string) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(99)) // resets at now+3h
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_STAY", "3")
	t.Setenv("CSM_TEST_TRANSCRIPT", transcript(t, lines...))
	c := newClock(now)
	r.Now = c.now
	var mu sync.Mutex
	var notes []string
	r.Notify = func(_, m string) {
		mu.Lock()
		notes = append(notes, m)
		mu.Unlock()
		c.set(now.Add(3*time.Hour + 2*time.Minute)) // the night goes by
	}
	var refreshed int32
	r.Refresh = func(name string) error {
		atomic.AddInt32(&refreshed, 1)
		pct := 99.0
		if name == "conta2" && c.now().After(now.Add(3*time.Hour)) {
			pct = 0 // its window reset
		}
		writeFile(t, r.P.ConfigJSON(name, r.Reg.IsPrimary(name)), fmt.Sprintf(
			`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q}}}}`,
			c.now().UnixMilli(), pct, c.now().Add(5*time.Hour).Format(time.RFC3339)))
		return nil
	}
	r.Prompt = noPrompt(t)
	start := time.Now()
	code, err := r.Auto(nil)
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("waited for Claude to exit instead of switching")
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], r.P.ProfileDir("conta2")+" --resume ") || !strings.HasSuffix(got[1], " continue") {
		t.Fatalf("got %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if j := strings.Join(notes, " | "); !strings.Contains(j, "Próximo reset: conta2") || !strings.Contains(j, "Continuando a conversa em conta2") {
		t.Fatalf("notes %q", notes)
	}
}

func TestLimitWaitEndsWhenClaudeGoesOnByItself(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(99))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	t.Setenv("CSM_TEST_STAY", "0.5")
	// The current account reset first and Claude already resumed on it.
	resumed := strings.Replace(tToolUse, `{"type":"assistant"`, `{"type":"assistant","timestamp":"2099-01-01T00:00:00.000Z"`, 1)
	t.Setenv("CSM_TEST_TRANSCRIPT", transcript(t, tPrompt, tAPI429, tNotice, tDuration, tResetNotice, tResetMeta, resumed))
	c := newClock(now)
	r.Now = c.now
	r.Notify = func(string, string) { c.set(now.Add(4 * time.Hour)) }
	r.Refresh = func(name string) error {
		writeFile(t, r.P.ConfigJSON(name, r.Reg.IsPrimary(name)), freshJSON(0))
		return nil
	}
	r.Prompt = func(string) bool { return false } // asked only after Claude exits
	code, err := r.Auto(nil)
	if err != nil || code != 3 { // 143 would mean csm cut Claude off mid-work
		t.Fatalf("code=%d err=%v", code, err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

func TestNextTry(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), freshJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(99))
	if got, want := r.nextTry("principal", "principal", map[string]time.Time{}), now.Add(3*time.Hour+resetSlack); !got.Equal(want) {
		t.Fatalf("soonest reset: got %v want %v", got, want)
	}
	// conta2 hit the limit in this run but its cache shows room: retry after retryAfter.
	writeFile(t, r.P.ProfileJSON("conta2"), freshJSON(20))
	hit := map[string]time.Time{"conta2": now.Add(-5 * time.Minute)}
	if got, want := r.nextTry("principal", "principal", hit), now.Add(5*time.Minute); !got.Equal(want) {
		t.Fatalf("hit retry: got %v want %v", got, want)
	}
	hit["conta2"] = now.Add(-time.Hour)
	if got, want := r.nextTry("principal", "principal", hit), now.Add(minTry); !got.Equal(want) {
		t.Fatalf("floor: got %v want %v", got, want)
	}
	// Nothing known about the others.
	writeFile(t, r.P.ProfileJSON("conta2"), "{}")
	if got, want := r.nextTry("principal", "principal", map[string]time.Time{}), now.Add(fallbackTry); !got.Equal(want) {
		t.Fatalf("fallback: got %v want %v", got, want)
	}
}

func TestWarnMsg(t *testing.T) {
	for _, c := range []struct {
		auto, rotates bool
		want          string
	}{
		{true, true, "troca sozinho"},
		{true, false, "não tem rodízio"},
		{false, true, "Ao sair (/exit)"},
	} {
		if got := warnMsg("principal", 99, c.auto, c.rotates); !strings.Contains(got, c.want) || !strings.Contains(got, "principal em 99%") {
			t.Errorf("auto=%v rotates=%v: %q", c.auto, c.rotates, got)
		}
	}
}

// fiveAndWeeklyJSON sets both windows; the 5h one resets in 3h.
func fiveAndWeeklyJSON(five, seven float64, weekly time.Duration) string {
	return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":1,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q},"seven_day":{"utilization":%v,"resets_at":%q}}}}`,
		five, now.Add(3*time.Hour).Format(time.RFC3339), seven, now.Add(weekly).Format(time.RFC3339))
}

// conta2's week ends first but its 5h window is nearly full: rodízio opens
// it, balancear prefers the primary's free window.
func setupBalanceCase(t *testing.T) (Runner, string) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), fiveAndWeeklyJSON(10, 0, 144*time.Hour))         // 0.625
	writeFile(t, r.P.ProfileJSON("conta2"), fiveAndWeeklyJSON(90, 50, 24*time.Hour)) // 0.208
	return r, log
}

func TestAutoBalanceOpensHighestScore(t *testing.T) {
	r, log := setupBalanceCase(t)
	r.Mode = registry.ModeBalance
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "primary ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoRotationStillOpensSoonestWeekly(t *testing.T) {
	r, log := setupBalanceCase(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], r.P.ProfileDir("conta2")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestBalanceModeComesFromRegistry(t *testing.T) {
	r, log := setupBalanceCase(t)
	r.Reg.Mode = registry.ModeBalance
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "primary ") {
		t.Fatalf("got %q", got)
	}
}

func TestLimitSwitchInBalanceUsesScore(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), fiveAndWeeklyJSON(80, 50, 24*time.Hour)) // 0.42
	addProfile(t, &r, "conta3", true, fiveAndWeeklyJSON(0, 0, 144*time.Hour))        // 0.69
	r.Mode = registry.ModeBalance
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], r.P.ProfileDir("conta3")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestEnvExportsProfileAndSession(t *testing.T) {
	r, _ := newTestRunner(t)
	t.Setenv("CSM_PROFILE", "velho")
	t.Setenv("CSM_SESSION", "velha")
	r.Session = "abc"
	var prof, sess []string
	for _, kv := range r.Env("conta2") {
		if strings.HasPrefix(kv, "CSM_PROFILE=") {
			prof = append(prof, kv)
		}
		if strings.HasPrefix(kv, "CSM_SESSION=") {
			sess = append(sess, kv)
		}
	}
	if !reflect.DeepEqual(prof, []string{"CSM_PROFILE=conta2"}) || !reflect.DeepEqual(sess, []string{"CSM_SESSION=abc"}) {
		t.Fatalf("%q %q", prof, sess)
	}
	r.Session = ""
	for _, kv := range r.Env("principal") {
		if strings.HasPrefix(kv, "CSM_SESSION=") {
			t.Fatalf("stale session %q", kv)
		}
	}
}

func TestLaunchOffersDelegationWhenItDrives(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(log + ".asp"); err != nil || !strings.Contains(string(b), "csm delegar") {
		t.Fatalf("%q %v", b, err)
	}
}

func TestLaunchKeepsUserSystemPrompt(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	if _, err := r.Auto([]string{"--append-system-prompt", "meu"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(log + ".asp"); string(b) != "meu" {
		t.Fatalf("%q", b)
	}
}

func TestLaunchSkipsDelegationPromptWithOneAccount(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	if err := r.Reg.SetRotation("conta2", false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log + ".asp"); err == nil {
		t.Fatal("prompt added with a single account")
	}
}

func TestLimitSwitchListsPendingDelegations(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	sid := "33333333-3333-4333-8333-333333333333"
	proj := os.Getenv("CSM_TEST_PROJ")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(proj, sid+".jsonl"), "x")
	st := runs.Store{Dir: r.P.RunsDir()}
	for _, m := range []runs.Meta{
		{ID: "d1", Session: sid, State: runs.Done, StartedAt: now},
		{ID: "d2", Session: sid, State: runs.Running, PID: os.Getpid(), StartedAt: now.Add(time.Minute)},
		{ID: "d3", Session: "outra", State: runs.Done, StartedAt: now},
	} {
		if err := st.Create(m); err != nil {
			t.Fatal(err)
		}
	}
	lock, err := st.Hold("d2") // d2's runner is alive
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := r.Auto([]string{"--resume", sid}); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	want := r.P.ProfileDir("conta2") + " --resume " + sid + " continue. Delegações desta sessão: d1 pronta → csm delegar --relatorio d1; d2 rodando → csm delegar --aguardar d2 (em background)."
	if len(got) != 2 || got[1] != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestNormalExitWarnsAboutRunningDelegations(t *testing.T) {
	r, _ := newTestRunner(t)
	var out bytes.Buffer
	r.Out = &out
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	st := runs.Store{Dir: r.P.RunsDir()}
	if err := st.Create(runs.Meta{ID: "d1", Cwd: r.Cwd, State: runs.Running, PID: os.Getpid(), StartedAt: now}); err != nil {
		t.Fatal(err)
	}
	lock, err := st.Hold("d1") // d1's runner is alive
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1 delegação(ões) ainda rodando (csm delegar --lista)") {
		t.Fatalf("%q", out.String())
	}
}

func withAccount(js, account, billing string) string {
	return strings.Replace(js, "{", fmt.Sprintf(`{"oauthAccount":{"accountUuid":%q,"billingType":%q,"organizationType":"claude_pro"},`, account, billing), 1)
}

func TestPoolSkipsInactiveAndDuplicateAccounts(t *testing.T) {
	r, _ := newTestRunner(t)
	for _, n := range []string{"conta3", "conta4"} {
		if err := r.Reg.Add(n); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(r.P.ProfileDir(n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, r.P.PrimaryJSON(), withAccount(usageJSON(10), "acc-a", "stripe_subscription"))
	writeFile(t, r.P.ProfileJSON("conta2"), withAccount(usageJSON(10), "acc-b", "none"))                // unpaid
	writeFile(t, r.P.ProfileJSON("conta3"), withAccount(usageJSON(10), "acc-a", "stripe_subscription")) // same as principal
	writeFile(t, r.P.ProfileJSON("conta4"), withAccount(usageJSON(10), "acc-c", "stripe_subscription"))
	names := func(c []usage.Candidate) (out []string) {
		for _, x := range c {
			out = append(out, x.Name)
		}
		return out
	}
	if got := names(r.pool("")); !reflect.DeepEqual(got, []string{"principal", "conta4"}) {
		t.Fatalf("pool(\"\") = %v", got)
	}
	// The account a run started on keeps its place, even unpaid or shared.
	if got := names(r.pool("conta3")); !reflect.DeepEqual(got, []string{"conta3", "conta4"}) {
		t.Fatalf("pool(conta3) = %v", got)
	}
	if got := names(r.pool("conta2")); !reflect.DeepEqual(got, []string{"principal", "conta2", "conta4"}) {
		t.Fatalf("pool(conta2) = %v", got)
	}
}

func TestLimitSwitchMovesSessionToNextAccount(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), withAccount(usageJSON(10), "acc-a", "stripe_subscription"))
	writeFile(t, r.P.ProfileJSON("conta2"), withAccount(usageJSON(20), "acc-b", "stripe_subscription"))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	m := regexp.MustCompile(`--session-id ([0-9a-f-]{36})`).FindStringSubmatch(got[0])
	if m == nil {
		t.Fatalf("got %q", got)
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("CSM_TEST_PROJ"), m[1]+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"accountUuid":"acc-b","organizationUuid":"","sessionId":"` + m[1] + `","type":"session-owner","via":"login"}`
	if !strings.Contains(string(b), want) {
		t.Fatalf("transcript has no owner record for conta2:\n%s", b)
	}
}

func TestManualSwitchResumesOnRequestedAccount(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), withAccount(usageJSON(10), "acc-a", "stripe_subscription"))
	writeFile(t, r.P.ProfileJSON("conta2"), withAccount(usageJSON(20), "acc-b", "stripe_subscription"))
	t.Setenv("CSM_TEST_SWITCH_ON", "primary")
	t.Setenv("CSM_TEST_SWITCH_TO", "conta2")
	var out strings.Builder
	r.Out = &out
	r.Prompt = noPrompt(t)
	if _, err := r.Use("principal", nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 {
		t.Fatalf("want 2 launches, got %q", got)
	}
	m := regexp.MustCompile(`--session-id ([0-9a-f-]{36})`).FindStringSubmatch(got[0])
	if m == nil {
		t.Fatalf("got %q", got)
	}
	if want := r.P.ProfileDir("conta2") + " --resume " + m[1]; strings.TrimSpace(got[1]) != want {
		t.Fatalf("second launch = %q, want %q (no continue prompt)", got[1], want)
	}
	if !strings.Contains(out.String(), "trocando de principal para conta2 (pedido seu)") {
		t.Fatalf("output: %q", out.String())
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("CSM_TEST_PROJ"), m[1]+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"accountUuid":"acc-b"`) {
		t.Fatalf("transcript has no owner record for conta2:\n%s", b)
	}
}

func TestManualSwitchFollowsHookSession(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	const sid = "11111111-2222-3333-4444-555555555555"
	writeFile(t, filepath.Join(mkdir(t, os.Getenv("CSM_TEST_PROJ")), sid+".jsonl"), "x\n")
	t.Setenv("CSM_TEST_SWITCH_ON", "primary")
	t.Setenv("CSM_TEST_SWITCH_TO", "conta2")
	t.Setenv("CSM_TEST_HOOK_SID", sid)
	r.Prompt = noPrompt(t)
	if _, err := r.Use("principal", nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasSuffix(strings.TrimSpace(got[1]), "--resume "+sid) {
		t.Fatalf("got %q, want resume of the session the hook reported", got)
	}
}

// A request for a profile csm doesn't know is dropped with a notice; Claude
// stays open (the request file is the user's own, but nothing trusts it to
// name a real profile).
func TestManualSwitchIgnoresUnknownProfile(t *testing.T) {
	for _, bad := range []string{"../fora", "nao-existe"} {
		r, log := newTestRunner(t)
		writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
		writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
		t.Setenv("CSM_TEST_SWITCH_ON", "primary")
		t.Setenv("CSM_TEST_SWITCH_TO", bad)
		t.Setenv("CSM_TEST_STAY", "0.3")
		var out strings.Builder
		r.Out = &out
		var notes []string
		r.Notify = func(title, msg string) { notes = append(notes, msg) }
		r.Prompt = noPrompt(t)
		if _, err := r.Use("principal", nil); err != nil {
			t.Fatal(err)
		}
		if got := readLog(t, log); len(got) != 1 {
			t.Fatalf("%s: closed Claude for it: %q", bad, got)
		}
		if strings.Contains(out.String(), "trocando") || len(notes) != 1 || !strings.Contains(notes[0], "não existe") {
			t.Fatalf("%s: out %q notes %q", bad, out.String(), notes)
		}
	}
}

func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSwitchTarget(t *testing.T) {
	r, _ := newTestRunner(t)
	if err := r.Reg.Add("adm"); err != nil {
		t.Fatal(err)
	}
	if err := r.Reg.Add("pago-nao"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"adm", "pago-nao"} {
		mkdir(t, r.P.ProfileDir(n))
	}
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(100))
	writeFile(t, r.P.ProfileJSON("adm"), usageJSON(40))
	writeFile(t, r.P.ProfileJSON("pago-nao"), withAccount(usageJSON(0), "acc-x", "none"))
	r.Reg.NoRotation = []string{"adm"}
	r.LoggedIn = func(n string) bool { return n != "sem-login" }

	cases := []struct {
		current, name, want string
		same                bool
		err                 string
	}{
		{"principal", "adm", "adm", false, ""},                     // rotation off: allowed
		{"principal", "principal", "principal", true, ""},          // same account: no-op
		{"principal", "nada", "", false, "não existe"},             // unknown
		{"principal", "conta2", "", false, "no limite até"},        // at the limit
		{"principal", "pago-nao", "", false, "assinatura inativa"}, // no paid plan
	}
	for _, c := range cases {
		got, same, err := r.SwitchTarget(c.current, c.name)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s→%s: err = %v, want %q", c.current, c.name, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want || same != c.same {
			t.Errorf("%s→%s = %q %v %v, want %q %v", c.current, c.name, got, same, err, c.want, c.same)
		}
	}

	if err := r.Reg.Add("sem-login"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.SwitchTarget("principal", "sem-login"); err == nil || !strings.Contains(err.Error(), "/login") {
		t.Errorf("sem-login: err = %v", err)
	}
}

func TestSwitchTargetWithoutNamePicksBestOther(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	if got, _, err := r.SwitchTarget("principal", ""); err != nil || got != "conta2" {
		t.Fatalf("got %q %v, want conta2", got, err)
	}
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(100))
	if _, _, err := r.SwitchTarget("principal", ""); err == nil {
		t.Fatal("want error when no other account has room")
	}
}
