package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"claude-subscription-manager/internal/delegate"
)

// claudeCaller is the Claude session that called csm, if any.
type claudeCaller struct {
	found  bool // a claude process is among csm's ancestors
	bypass bool // it was started skipping permission prompts
}

// escalation lists what a delegation would allow beyond what the calling
// Claude allows itself: --dsp, and --permitir rules that allow any command.
// None count when csm was called from a terminal (the user typed it), from a
// Claude that already skips permissions, or when csm.json allows it.
func escalation(opts delegate.Options, caller claudeCaller, allowUnsafe bool) []string {
	if !caller.found || caller.bypass || allowUnsafe {
		return nil
	}
	var out []string
	if opts.DSP {
		out = append(out, "--dsp")
	}
	for _, r := range opts.Allow {
		if delegate.AnyCommand(r) {
			out = append(out, "--permitir "+r)
		}
	}
	return out
}

// findCaller is callerClaude; tests replace it.
var findCaller = callerClaude

// callerClaude finds the nearest claude process from pid (csm's parent) up:
// the session a delegation answers to. Only a process whose program is
// claude counts, since other command lines carry any text (a shell -c holds
// the whole command it runs).
func callerClaude(pid int) claudeCaller {
	for i := 0; i < 64 && pid > 1; i++ {
		ppid, args, ok := procInfo(pid)
		if !ok {
			break
		}
		if isClaude(args) {
			return claudeCaller{found: true, bypass: skipsPermissions(args)}
		}
		pid = ppid
	}
	// Claude Code marks the shells it runs: with no claude in sight, assume
	// one that asks for permission.
	return claudeCaller{found: os.Getenv("CLAUDECODE") == "1"}
}

// procInfo returns a process's parent and command line; tests replace it.
var procInfo = func(pid int) (ppid int, args string, ok bool) {
	out, err := exec.Command("ps", "-ww", "-o", "ppid=", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, "", false
	}
	field, rest, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if ppid, err = strconv.Atoi(field); err != nil {
		return 0, "", false
	}
	return ppid, strings.TrimSpace(rest), true
}

// isClaude: the command line runs Claude Code, as the program or as the
// script node or bun runs (npm installs).
func isClaude(args string) bool {
	f := strings.Fields(args)
	if len(f) == 0 {
		return false
	}
	prog := filepath.Base(f[0])
	if (prog == "node" || prog == "bun") && len(f) > 1 {
		return filepath.Base(f[1]) == "claude" || strings.HasSuffix(f[1], "/claude-code/cli.js")
	}
	return prog == "claude"
}

// skipsPermissions: the claude command line starts it without permission
// prompts.
func skipsPermissions(args string) bool {
	f := strings.Fields(args)
	for i, a := range f {
		switch {
		case a == "--dangerously-skip-permissions", a == "--permission-mode=bypassPermissions":
			return true
		case a == "--permission-mode" && i+1 < len(f) && f[i+1] == "bypassPermissions":
			return true
		}
	}
	return false
}
