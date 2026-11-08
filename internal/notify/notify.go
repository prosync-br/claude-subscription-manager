// Package notify shows a desktop notification; failures are ignored.
package notify

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Desktop shows title and msg, with the current folder as subtitle. On macOS
// it uses terminal-notifier when installed, like Claude Code's own
// notifications: clicking brings the terminal forward, and a newer notice
// from the same csm replaces the older one.
func Desktop(title, msg string) {
	project := ""
	if wd, err := os.Getwd(); err == nil {
		project = filepath.Base(wd)
	}
	switch runtime.GOOS {
	case "darwin":
		if p, err := exec.LookPath("terminal-notifier"); err == nil {
			_ = exec.Command(p, notifierArgs(title, msg, project, os.Getenv("__CFBundleIdentifier"), os.Getpid())...).Run()
			return
		}
		script := fmt.Sprintf("display notification %s with title %s subtitle %s sound name \"Glass\"",
			quote(msg), quote(title), quote(project))
		_ = exec.Command("osascript", "-e", script).Run()
	case "linux":
		if p, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(p, title, msg).Run()
		}
	}
}

func notifierArgs(title, msg, project, bundle string, pid int) []string {
	args := []string{"-title", title, "-message", msg, "-sound", "Glass", "-group", fmt.Sprintf("csm-%d", pid)}
	if project != "" {
		args = append(args, "-subtitle", project)
	}
	if bundle != "" {
		args = append(args, "-activate", bundle)
	}
	return args
}

// quote makes an AppleScript string literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
