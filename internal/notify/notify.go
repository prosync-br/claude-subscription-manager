// Package notify shows a desktop notification; failures are ignored.
package notify

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

func Desktop(title, msg string) {
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf("display notification %s with title %s", quote(msg), quote(title))
		_ = exec.Command("osascript", "-e", script).Run()
	case "linux":
		if p, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(p, title, msg).Run()
		}
	}
}

// quote makes an AppleScript string literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
