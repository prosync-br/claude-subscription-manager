package main

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"claude-subscription-manager/internal/delegate"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
)

func TestEscalation(t *testing.T) {
	risky := delegate.Options{DSP: true, Allow: []string{"Bash(go test *)", "Bash(*)", "Read"}}
	want := []string{"--dsp", "--permitir Bash(*)"}
	prompting := claudeCaller{found: true}
	if got := escalation(risky, prompting, false); !reflect.DeepEqual(got, want) {
		t.Fatalf("prompting Claude: %q", got)
	}
	// Nothing to escalate from: a terminal, a Claude that skips permissions
	// already, or the user allowed it in csm.json.
	for _, c := range []struct {
		caller claudeCaller
		allow  bool
	}{{claudeCaller{}, false}, {claudeCaller{found: true, bypass: true}, false}, {prompting, true}} {
		if got := escalation(risky, c.caller, c.allow); got != nil {
			t.Errorf("%+v allow=%v: %q", c.caller, c.allow, got)
		}
	}
	if got := escalation(delegate.Options{Allow: []string{"Bash(go test *)", "Bash(go test)"}}, prompting, false); got != nil {
		t.Fatalf("narrow rules: %q", got)
	}
}

func TestClaudeProcess(t *testing.T) {
	cases := []struct {
		args           string
		claude, bypass bool
	}{
		{"/Users/x/.local/bin/claude --append-system-prompt csm: use --dsp\nmais --dangerously-skip-permissions --resume", true, true},
		{"claude --permission-mode bypassPermissions", true, true},
		{"claude --permission-mode=bypassPermissions", true, true},
		{"node /opt/homebrew/bin/claude --dangerously-skip-permissions", true, true},
		{"claude --allow-dangerously-skip-permissions", true, false},
		{"claude --permission-mode acceptEdits", true, false},
		// A shell's command line holds the command it runs: never a claude.
		{"/bin/zsh -c csm delegar --dsp x # claude --dangerously-skip-permissions", false, false},
		{"/usr/local/bin/claude-wrapper --dangerously-skip-permissions", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		if got := isClaude(c.args); got != c.claude {
			t.Errorf("isClaude(%q) = %v", c.args, got)
		}
		if got := c.claude && skipsPermissions(c.args); got != c.bypass {
			t.Errorf("skipsPermissions(%q) = %v", c.args, got)
		}
	}
}

func TestCallerClaudeIsTheNearestClaude(t *testing.T) {
	procs := map[int]struct {
		ppid int
		args string
	}{
		10: {11, "/bin/zsh -c csm delegar --dsp # claude --dangerously-skip-permissions"},
		11: {12, "/x/claude --permission-mode acceptEdits"}, // e.g. a delegation worker
		12: {13, "/x/claude --dangerously-skip-permissions"},
		13: {1, "csm run --dsp"},
		20: {21, "/bin/zsh -c csm delegar x"},
		21: {13, "/x/claude --dangerously-skip-permissions"},
		30: {31, "-zsh"},
		31: {1, "/Applications/Terminal.app/Contents/MacOS/Terminal"},
	}
	defer func(f func(int) (int, string, bool)) { procInfo = f }(procInfo)
	procInfo = func(pid int) (int, string, bool) {
		p, ok := procs[pid]
		return p.ppid, p.args, ok
	}
	t.Setenv("CLAUDECODE", "")
	for start, want := range map[int]claudeCaller{
		10: {found: true},
		20: {found: true, bypass: true},
		30: {},
		99: {}, // ps found nothing
	} {
		if got := callerClaude(start); got != want {
			t.Errorf("from %d: %+v", start, got)
		}
	}
	// Claude Code marks its shells; if ps can't see a claude above, assume
	// one that asks for permission.
	t.Setenv("CLAUDECODE", "1")
	if got := callerClaude(99); got != (claudeCaller{found: true}) {
		t.Fatalf("CLAUDECODE without ps: %+v", got)
	}
}

func TestDelegarRefusesEscalationBeforeStarting(t *testing.T) {
	defer func(f func(int) claudeCaller) { findCaller = f }(findCaller)
	findCaller = func(int) claudeCaller { return claudeCaller{found: true} }
	home := t.TempDir()
	p := paths.Paths{Home: home}
	var errw bytes.Buffer
	a := &app{p: p, reg: registry.Default(), out: &bytes.Buffer{}, errw: &errw}
	code, err := a.delegar([]string{"faça", "--dsp"})
	if code != 2 || err == nil || !strings.Contains(err.Error(), "--dsp") || !strings.Contains(err.Error(), "allowUnsafeDelegation") {
		t.Fatalf("%d %v", code, err)
	}
	if _, err := os.Stat(p.RunsDir()); err == nil {
		t.Fatal("created a run before refusing")
	}
}
