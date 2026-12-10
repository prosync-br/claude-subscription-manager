package refresh

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/usage"
)

// fakeClaude mimics the interactive flow: trust prompt, ready footer,
// writes the usage cache on /usage and exits on /exit.
const fakeClaude = `#!/bin/sh
printf 'Quick safety check: do you trust this folder?\n'
IFS= read -r a
printf 'ready (shift+tab to cycle)\n'
while IFS= read -r line; do
  case "$line" in
    *"/usage"*) printf '{"cachedUsageUtilization":{"fetchedAtMs":%s000,"utilization":{"five_hour":{"utilization":7,"resets_at":"2030-01-01T00:00:00Z"}}}}' "$(date +%s)" > "$CSM_TEST_JSON" ;;
    *"/exit"*) exit 0 ;;
  esac
done
`

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fakeclaude")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunUpdatesCache(t *testing.T) {
	d := t.TempDir()
	jsonPath := filepath.Join(d, ".claude.json")
	err := Run(Options{
		Bin:      script(t, fakeClaude),
		Env:      append(os.Environ(), "CSM_TEST_JSON="+jsonPath),
		Dir:      filepath.Join(d, "work"),
		JSONPath: jsonPath,
		Timeout:  10 * time.Second,
		Step:     50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	u := usage.Read(jsonPath)
	if !u.Known || u.FiveHour.Pct != 7 {
		t.Fatalf("cache not written: %+v", u)
	}
}

func freshCache(t *testing.T, path, oauthID, cacheID string) {
	t.Helper()
	body := fmt.Sprintf(`{"oauthAccount":{"accountUuid":%q},"cachedUsageUtilization":{"fetchedAtMs":%d,"accountUuid":%q,"utilization":{"five_hour":{"utilization":3,"resets_at":"2030-01-01T00:00:00Z"}}}}`,
		oauthID, time.Now().Add(-10*time.Second).UnixMilli(), cacheID)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunSkipsFreshCache(t *testing.T) {
	d := t.TempDir()
	jsonPath := filepath.Join(d, ".claude.json")
	freshCache(t, jsonPath, "acc-1", "acc-1")
	start := time.Now()
	err := Run(Options{
		Bin:      filepath.Join(d, "missing-claude"), // would fail if started
		Env:      os.Environ(),
		Dir:      d,
		JSONPath: jsonPath,
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("fresh cache should return at once")
	}
}

func TestRunRefreshesCacheFromOtherAccount(t *testing.T) {
	d := t.TempDir()
	jsonPath := filepath.Join(d, ".claude.json")
	freshCache(t, jsonPath, "acc-new", "acc-old")
	err := Run(Options{
		Bin:      script(t, fakeClaude),
		Env:      append(os.Environ(), "CSM_TEST_JSON="+jsonPath),
		Dir:      filepath.Join(d, "work"),
		JSONPath: jsonPath,
		Timeout:  10 * time.Second,
		Step:     50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if u := usage.Read(jsonPath); u.FiveHour.Pct != 7 {
		t.Fatalf("cache from another account was kept: %+v", u)
	}
}

// rateLimitedClaude answers /usage the way Claude Code 2.1.332's fullscreen
// renderer does when the usage endpoint is throttled: cursor moves for spaces.
const rateLimitedClaude = `#!/bin/sh
printf 'ready (shift+tab to cycle)\n'
while IFS= read -r line; do
  case "$line" in
    *"/usage"*) printf '\033[31m\342\234\230\033[39m The\033[1Cusage\033[1Cpage is rate limited until 11:54am.\n' ;;
    *"/exit"*) exit 0 ;;
  esac
done
`

func TestRunStopsWhenRateLimited(t *testing.T) {
	d := t.TempDir()
	start := time.Now()
	err := Run(Options{
		Bin:      script(t, rateLimitedClaude),
		Env:      os.Environ(),
		Dir:      d,
		JSONPath: filepath.Join(d, ".claude.json"),
		Timeout:  20 * time.Second,
		Step:     50 * time.Millisecond,
	})
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "11:54am") {
		t.Fatalf("missing the time in %q", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("waited for the timeout instead of stopping")
	}
}

func TestScreenText(t *testing.T) {
	got := screenText([]byte("\x1b[1mClaude\x1b[22m\x1b[1CCode\x1b[3Cv2\x1b]0;title\x07"))
	if got != "Claude Code   v2" {
		t.Fatalf("got %q", got)
	}
}

func TestRunTimesOut(t *testing.T) {
	d := t.TempDir()
	start := time.Now()
	err := Run(Options{
		Bin:      script(t, "#!/bin/sh\nsleep 30\n"),
		Env:      os.Environ(),
		Dir:      d,
		JSONPath: filepath.Join(d, ".claude.json"),
		Timeout:  time.Second,
		Step:     50 * time.Millisecond,
	})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("did not stop the hung process in time")
	}
}
