package runner

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"time"

	"claude-subscription-manager/internal/session"
)

// limitPrompt is sent to the next account so the stopped work carries on.
const limitPrompt = "continue"

// hookSettings is a --settings value that makes Claude Code write the
// StopFailure payload to marker when a turn ends on the usage limit. Claude
// has already stopped by then, so closing it cuts no work.
func hookSettings(marker string) (string, error) {
	quoted := "'" + strings.ReplaceAll(marker, "'", `'\''`) + "'"
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type group struct {
		Matcher string `json:"matcher"`
		Hooks   []hook `json:"hooks"`
	}
	b, err := json.Marshal(map[string]map[string][]group{"hooks": {"StopFailure": {{
		Matcher: "rate_limit",
		Hooks:   []hook{{Type: "command", Command: "cat > " + quoted}},
	}}}})
	return string(b), err
}

// readMarker returns the session the hook reported; false while the file is
// missing or still being written.
func readMarker(path string) (sessionID string, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var m struct {
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(b, &m) != nil {
		return "", false
	}
	return m.SessionID, true
}

// hasSettings reports a user --settings flag, which would replace csm's hook.
func hasSettings(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return a == "--settings" || strings.HasPrefix(a, "--settings=")
	})
}

// continueArgs resumes the session on the next account and sends limitPrompt.
// An unknown session opens the picker, where there is nothing to send it to.
func continueArgs(projDir, id string, rest []string) []string {
	args := session.NextArgs(projDir, id, rest)
	if id == "" {
		return args
	}
	return slices.Insert(args, 2, limitPrompt)
}

func (r Runner) limitPoll() time.Duration {
	if r.LimitPoll > 0 {
		return r.LimitPoll
	}
	return time.Second
}
