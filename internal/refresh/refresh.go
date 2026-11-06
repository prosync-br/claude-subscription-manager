// Package refresh opens Claude Code in a pseudo-terminal, runs /usage so it
// writes its usage cache, then exits. Nothing is sent to the model, so it
// costs no usage. It depends on on-screen text ("trust", "shift+tab",
// "shortcuts"); if that changes it times out and the old data is kept.
package refresh

import (
	"bytes"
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

func Run(o Options) error {
	if o.Step <= 0 {
		o.Step = time.Second
	}
	before := usage.Read(o.JSONPath).FetchedAt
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
	wait := func(cond func() bool) bool {
		for time.Now().Before(deadline) {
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
	time.Sleep(2 * o.Step)
	send("/usage")
	time.Sleep(o.Step)
	send("\r")
	updated := wait(func() bool { return usage.Read(o.JSONPath).FetchedAt.After(before) })
	send("\x1b")
	time.Sleep(o.Step / 2)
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

func withTerm(env []string) []string {
	for _, kv := range env {
		if strings.HasPrefix(kv, "TERM=") {
			return env
		}
	}
	return append(append([]string{}, env...), "TERM=xterm-256color")
}
