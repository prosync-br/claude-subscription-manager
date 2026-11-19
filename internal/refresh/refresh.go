// Package refresh opens Claude Code in a pseudo-terminal, runs /usage so it
// writes its usage cache, then exits. Nothing is sent to the model, so it
// costs no usage. It depends on on-screen text ("trust", "shift+tab",
// "shortcuts"); if that changes it times out and the old data is kept.
package refresh

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"

	"claude-subscription-manager/internal/usage"
)

var ErrTimeout = errors.New("tempo esgotado esperando o Claude Code")

type Options struct {
	Bin      string        // claude binary
	Env      []string      // full environment (CLAUDE_CONFIG_DIR already set)
	Dir      string        // neutral working dir, created if missing
	JSONPath string        // .claude.json whose cache must update
	Timeout  time.Duration // whole operation
	Step     time.Duration // base pause between keystrokes (default 1s)
}

// MinAge is Claude Code's own floor: it does not rewrite the usage cache while
// the cached data for the logged-in account is younger than this (60s in
// 2.1.x), so opening it would only wait for the timeout.
const MinAge = 60 * time.Second

func Run(o Options) error {
	if o.Step <= 0 {
		o.Step = time.Second
	}
	cur := usage.Read(o.JSONPath)
	if cur.Known && time.Since(cur.FetchedAt) < MinAge && sameAccount(o.JSONPath) {
		return nil
	}
	before := cur.FetchedAt
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(o.Bin)
	cmd.Env = withTerm(o.Env)
	cmd.Dir = o.Dir
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 120})
	if err != nil {
		return err
	}
	defer ptmx.Close()

	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() {
		select {
		case <-exited:
		default:
			_ = cmd.Process.Kill()
			<-exited
		}
	}()

	var mu sync.Mutex
	var buf bytes.Buffer
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := ptmx.Read(b)
			if n > 0 {
				mu.Lock()
				buf.Write(b[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	seen := func(s string) bool {
		mu.Lock()
		defer mu.Unlock()
		return bytes.Contains(buf.Bytes(), []byte(s))
	}
	clear := func() { mu.Lock(); buf.Reset(); mu.Unlock() }
	send := func(s string) { _, _ = ptmx.Write([]byte(s)) }

	deadline := time.Now().Add(o.Timeout)
	waitUntil := func(until time.Time, cond func() bool) bool {
		if until.After(deadline) {
			until = deadline
		}
		for time.Now().Before(until) {
			if cond() {
				return true
			}
			select {
			case <-exited:
				return cond()
			case <-time.After(100 * time.Millisecond):
			}
		}
		return false
	}
	wait := func(cond func() bool) bool { return waitUntil(deadline, cond) }

	trusted := false
	ready := wait(func() bool {
		if seen("shift+tab") || seen("shortcuts") {
			return true
		}
		if !trusted && seen("trust") {
			// Folder trust dialog defaults to "No, exit": move down to "Yes".
			trusted = true
			time.Sleep(o.Step)
			send("\x1b[B")
			time.Sleep(o.Step / 2)
			send("\r")
			clear()
		}
		return false
	})
	if !ready {
		return ErrTimeout
	}
	// Type the command, wait for the prompt to echo it, then press Enter.
	// Keystrokes sent before the input box is listening are dropped, so the
	// command is retyped (after clearing the line) until it shows up.
	typed := false
	for i := 0; i < 4 && !typed; i++ {
		time.Sleep(o.Step / 4)
		clear()
		send("\x15/usage") // Ctrl-U clears whatever partial input is there
		typed = waitUntil(time.Now().Add(o.Step), func() bool { return seen("/usage") })
	}
	time.Sleep(o.Step / 5)
	send("\r")
	updated := wait(func() bool { return usage.Read(o.JSONPath).FetchedAt.After(before) })
	send("\x1b")
	time.Sleep(o.Step / 5)
	send("/exit\r")
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
	}
	if !updated {
		return ErrTimeout
	}
	return nil
}

// sameAccount reports whether the usage cache belongs to the account logged in
// to this config (Claude Code discards a cache from another account). Missing
// ids count as a match.
func sameAccount(jsonPath string) bool {
	b, err := os.ReadFile(jsonPath)
	if err != nil {
		return false
	}
	var f struct {
		OAuth *struct {
			UUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
		Cached *struct {
			UUID string `json:"accountUuid"`
		} `json:"cachedUsageUtilization"`
	}
	if json.Unmarshal(b, &f) != nil {
		return false
	}
	if f.OAuth == nil || f.Cached == nil || f.OAuth.UUID == "" || f.Cached.UUID == "" {
		return true
	}
	return f.OAuth.UUID == f.Cached.UUID
}

func withTerm(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") {
			return env
		}
	}
	return append(append([]string{}, env...), "TERM=xterm-256color")
}
