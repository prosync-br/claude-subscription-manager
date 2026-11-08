package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Transcript lines shaped like Claude Code's (only the fields csm reads).
const (
	tPrompt      = `{"type":"user","message":{"role":"user","content":"faz o deploy"}}`
	tTaskNote    = `{"type":"user","message":{"role":"user","content":"<task-notification> review done </task-notification>"}}`
	tToolResult  = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"Usage limit reached · continuing automatically at 12am"}]}}`
	tGrace       = `{"type":"user","isMeta":true,"message":{"role":"user","content":"[Usage limit reached; a short grace allowance remains, then this turn is cut off without warning.]"}}`
	tReply       = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Seu limite de uso foi atingido, então paro por aqui."}]}}`
	tStopSummary = `{"type":"system","subtype":"stop_hook_summary","level":"suggestion"}`
	tNotice      = `{"type":"system","subtype":"informational","level":"notice","content":"Usage limit reached · continuing automatically at 12am · esc to cancel"}`
	tDuration    = `{"type":"system","subtype":"turn_duration"}`
	tAPI429      = `{"type":"assistant","error":"rate_limit","isApiErrorMessage":true,"apiErrorStatus":429,"message":{"role":"assistant","content":[{"type":"text","text":"You've hit your 5-hour limit"}]}}`
	tBlob        = `{"type":"api-request-blob","message":{"content":[{"type":"text","text":"[Usage limit reached; a short grace allowance remains]"}]}}`
	tResetNotice = `{"type":"system","subtype":"informational","level":"notice","content":"Usage limit reset · continuing automatically"}`
	tResetMeta   = `{"type":"user","isMeta":true,"message":{"role":"user","content":"Your claude.ai usage limit has reset. Continue the task you were working on."}}`
	tToolUse     = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash"}]}}`
	tUserTalk    = `{"type":"user","message":{"role":"user","content":"o que acontece quando dá Usage limit reached?"}}`
)

func transcript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTurnHitLimit(t *testing.T) {
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		// What happened on 2026-11-08: the turn ends normally (Stop), no API error.
		{"grace stop, hook runs before the notice", []string{tPrompt, tReply, tTaskNote, tGrace, tReply, tStopSummary}, true},
		{"grace stop with notice", []string{tPrompt, tGrace, tReply, tStopSummary, tNotice, tDuration}, true},
		{"api 429", []string{tPrompt, tAPI429, tNotice, tDuration}, true},
		{"normal turn", []string{tPrompt, tReply, tStopSummary, tDuration}, false},
		{"limit was in an earlier turn", []string{tPrompt, tGrace, tReply, tNotice, tDuration, tPrompt, tReply, tStopSummary}, false},
		{"limit text only in a tool result", []string{tPrompt, tToolResult, tReply, tStopSummary}, false},
		{"limit text only in a request blob", []string{tPrompt, tBlob, tReply}, false},
		{"user talks about the limit", []string{tUserTalk, tReply, tStopSummary}, false},
		// Seen on 2026-10-29: after the reset Claude resumes with an injected note, not a prompt.
		{"auto-continue after reset", []string{tPrompt, tAPI429, tNotice, tDuration, tResetNotice, tResetMeta, tToolUse, tToolResult, tReply, tStopSummary}, false},
		{"auto-continue after reset, read late", []string{tPrompt, tAPI429, tNotice, tDuration, tResetNotice, tResetMeta, tReply, tStopSummary, tDuration}, false},
		{"broken lines are skipped", []string{tPrompt, `{"type":"sys`, tGrace, tReply}, true},
	}
	for _, c := range cases {
		if got := turnHitLimit(transcript(t, c.lines...)); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if turnHitLimit(filepath.Join(t.TempDir(), "missing.jsonl")) {
		t.Error("missing transcript must not count as limit")
	}
}

func TestTurnHitLimitReadsOnlyTheTail(t *testing.T) {
	big := `{"type":"api-request-blob","x":"` + strings.Repeat("a", 3<<20) + `"}`
	if !turnHitLimit(transcript(t, tPrompt, big, tGrace, tReply)) {
		t.Fatal("grace after a huge line must still be found")
	}
}

func TestHookEventLimited(t *testing.T) {
	grace := transcript(t, tPrompt, tGrace, tReply)
	normal := transcript(t, tPrompt, tReply)
	cases := []struct {
		ev   hookEvent
		want bool
	}{
		{hookEvent{Event: "StopFailure"}, true}, // the hook's matcher already filtered rate_limit
		{hookEvent{Event: "Stop", Transcript: grace}, true},
		{hookEvent{Event: "Stop", Transcript: normal}, false},
		{hookEvent{Event: ""}, false},
	}
	for _, c := range cases {
		if got := c.ev.limited(); got != c.want {
			t.Errorf("%+v: got %v", c.ev, got)
		}
	}
}

func TestHookSettingsAlsoWatchesStop(t *testing.T) {
	got, err := hookSettings("/tmp/m.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"Stop":[{"hooks"`) {
		t.Fatalf("got %s", got)
	}
}

func TestAnsweredSince(t *testing.T) {
	at := func(ts, line string) string {
		return strings.Replace(line, "{", `{"timestamp":"`+ts+`",`, 1)
	}
	limit := time.Date(2026, 11, 8, 5, 56, 44, 0, time.UTC)
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"idle on the limit menu", []string{at("2026-11-08T05:42:17.000Z", tReply), at("2026-11-08T05:42:18.000Z", tDuration)}, false},
		{"only the limit error after", []string{at("2026-11-08T05:42:17.000Z", tReply), at("2026-11-08T06:00:00.000Z", tAPI429)}, false},
		{"notes queued, no reply", []string{at("2026-11-08T05:42:17.000Z", tReply), at("2026-11-08T06:02:51.000Z", tTaskNote)}, false},
		{"replied after a reset", []string{at("2026-11-08T05:42:17.000Z", tReply), at("2026-11-08T07:51:00.000Z", tResetMeta), at("2026-11-08T07:51:05.000Z", tToolUse)}, true},
		{"no timestamps", []string{tReply, tToolUse}, false},
	}
	for _, c := range cases {
		if got := answeredSince(transcript(t, c.lines...), limit); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
