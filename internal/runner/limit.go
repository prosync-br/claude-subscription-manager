package runner

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"claude-subscription-manager/internal/session"
)

// limitPrompt is sent to the next account so the stopped work carries on.
const limitPrompt = "continue"

// hookSettings is a --settings value that makes Claude Code write the hook
// payload to marker whenever a turn ends: StopFailure for an API error on the
// limit, Stop for every other end, which csm checks against the transcript.
// Claude has already stopped by then, so closing it cuts no work.
func hookSettings(marker string) (string, error) {
	quoted := "'" + strings.ReplaceAll(marker, "'", `'\''`) + "'"
	type hook struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	type group struct {
		Matcher string `json:"matcher,omitempty"`
		Hooks   []hook `json:"hooks"`
	}
	write := []hook{{Type: "command", Command: "cat > " + quoted}}
	b, err := json.Marshal(map[string]map[string][]group{"hooks": {
		"StopFailure": {{Matcher: "rate_limit", Hooks: write}},
		"Stop":        {{Hooks: write}},
	}})
	return string(b), err
}

// limitHandler is what launch asks while Claude sits on the limit. Both return
// the account to close Claude for ("" keeps it open) and, when every account
// is on the limit, when to call wake to look again (zero: never).
type limitHandler struct {
	seen func(sessionID string)                     // any hook event: the session in use
	hit  func(sessionID string) (string, time.Time) // a turn just ended on the limit
	wake func() (string, time.Time)                 // the time hit or wake asked for came
}

// hookEvent is the part of a hook payload csm needs.
type hookEvent struct {
	SessionID  string `json:"session_id"`
	Event      string `json:"hook_event_name"`
	Transcript string `json:"transcript_path"`
}

// readMarker returns the last hook payload; false while the file is missing
// or still being written.
func readMarker(path string) (hookEvent, bool) {
	var e hookEvent
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &e) != nil {
		return hookEvent{}, false
	}
	return e, true
}

// noticeWait is how long to look again after a Stop that showed no limit:
// Claude writes its "Usage limit reached" notice right after the Stop hook.
var noticeWait = 1500 * time.Millisecond

// limited reports whether the turn ended on the usage limit. Besides the API
// error (StopFailure), Claude Code can stop gracefully: it warns the model
// that the limit was reached, the model wraps up, and the turn ends with a
// plain Stop. Only the transcript tells those apart from a normal stop.
func (e hookEvent) limited() bool {
	switch e.Event {
	case "StopFailure":
		return true // the hook's matcher already picked rate_limit
	case "Stop":
		if turnHitLimit(e.Transcript) {
			return true
		}
		time.Sleep(noticeWait)
		return turnHitLimit(e.Transcript)
	}
	return false
}

// tailSize bounds how much of a transcript csm reads; request dumps make
// single lines megabytes long, but the turn's last entries are small.
const tailSize = 1 << 20

type entry struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	IsMeta    bool            `json:"isMeta"`
	Subtype   string          `json:"subtype"`
	Content   json.RawMessage `json:"content"`
	Error     string          `json:"error"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func text(raw json.RawMessage) (string, bool) {
	var s string
	return s, json.Unmarshal(raw, &s) == nil
}

// prompt reports a message that starts a turn: something the user (or a
// task notification) sent, not a tool result or an injected note.
func (e entry) prompt() bool {
	if e.Type != "user" || e.IsMeta {
		return false
	}
	if _, ok := text(e.Message.Content); ok {
		return true
	}
	var blocks []struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(e.Message.Content, &blocks)
	return slices.ContainsFunc(blocks, func(b struct {
		Type string `json:"type"`
	}) bool {
		return b.Type == "text"
	})
}

// limitSign reports Claude Code's own limit markers. Only notes Claude Code
// writes count: what the user typed or a tool printed never does.
func (e entry) limitSign() bool {
	switch {
	case e.Type == "assistant" && e.Error == "rate_limit":
		return true
	case e.Type == "user" && e.IsMeta:
		s, _ := text(e.Message.Content)
		return strings.HasPrefix(s, "[Usage limit reached")
	case e.Type == "system" && e.Subtype == "informational":
		s, _ := text(e.Content)
		return strings.HasPrefix(s, "Usage limit reached")
	}
	return false
}

// readTail parses the transcript's last tailSize bytes; broken lines are
// skipped.
func readTail(path string) []entry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	start := max(info.Size()-tailSize, 0)
	b, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
	if err != nil {
		return nil
	}
	if start > 0 { // drop the line cut in half
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	var out []entry
	for _, line := range bytes.Split(b, []byte("\n")) {
		var e entry
		if json.Unmarshal(line, &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// turnHitLimit reports whether the transcript's last turn hit the limit.
func turnHitLimit(path string) bool {
	// A turn starts at a prompt or after the previous turn's turn_duration
	// (Claude resumes after a reset with an injected note, not a prompt).
	// The hook may be read after this turn's own turn_duration, so when the
	// open segment has no messages yet, the last closed turn is the one.
	var turn, closed []entry
	for _, e := range readTail(path) {
		switch {
		case e.Type == "system" && e.Subtype == "turn_duration":
			closed, turn = append(turn, e), nil
			continue
		case e.prompt():
			closed, turn = nil, nil
		}
		turn = append(turn, e)
	}
	if !slices.ContainsFunc(turn, entry.message) {
		turn = closed
	}
	return slices.ContainsFunc(turn, entry.limitSign)
}

// answeredSince reports a model reply written after t: Claude is working
// again, on its own after a reset or because the user sent something. The
// limit may have been hit by a background agent, whose errors live in its own
// transcript, so the main transcript only tells whether Claude moved on.
func answeredSince(path string, t time.Time) bool {
	return slices.ContainsFunc(readTail(path), func(e entry) bool {
		if e.Type != "assistant" || e.Error != "" {
			return false
		}
		at, err := time.Parse(time.RFC3339Nano, e.Timestamp)
		return err == nil && at.After(t)
	})
}

func (e entry) message() bool { return e.Type == "user" || e.Type == "assistant" }

// hasSettings reports a user --settings flag, which would replace csm's hook.
func hasSettings(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return a == "--settings" || strings.HasPrefix(a, "--settings=")
	})
}

// continueArgs resumes the session on the next account and sends prompt.
// An unknown session opens the picker, where there is nothing to send it to.
func continueArgs(projDir, id string, rest []string, prompt string) []string {
	args := session.NextArgs(projDir, id, rest)
	if id == "" {
		return args
	}
	return slices.Insert(args, 2, prompt)
}

func (r Runner) limitPoll() time.Duration {
	if r.LimitPoll > 0 {
		return r.LimitPoll
	}
	return time.Second
}
