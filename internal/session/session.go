// Package session tracks which Claude Code conversation a csm process owns,
// so an account switch resumes that exact conversation even when several
// terminals work in the same folder (--continue would pick the newest one).
package session

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	uuidRe   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)
)

func IsID(s string) bool { return uuidRe.MatchString(s) }

// NewID returns a random UUIDv4.
func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ProjectDir mirrors Claude Code's transcript folder for a working dir:
// every non-alphanumeric character becomes "-".
func ProjectDir(projectsRoot, cwd string) string {
	return filepath.Join(projectsRoot, nonAlnum.ReplaceAllString(cwd, "-"))
}

type file struct {
	id  string
	mod time.Time
}

// list returns session transcripts in dir, newest first.
func list(dir string) []file {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []file
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !IsID(id) || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, file{id, info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].mod.After(out[j].mod) })
	return out
}

// Latest is the most recently modified session in dir (what --continue picks).
func Latest(dir string) (string, bool) {
	if f := list(dir); len(f) > 0 {
		return f[0].id, true
	}
	return "", false
}

// ChangedSince lists sessions modified after t, newest first.
func ChangedSince(dir string, t time.Time) []string {
	var out []string
	for _, f := range list(dir) {
		if f.mod.After(t) {
			out = append(out, f.id)
		}
	}
	return out
}

func Exists(dir, id string) bool {
	_, err := os.Stat(filepath.Join(dir, id+".jsonl"))
	return err == nil
}

// Plan is how the first launch starts and which session it tracks.
type Plan struct {
	ID   string   // tracked session ("" = unknown until the session ends)
	Args []string // args for the first launch
	Rest []string // user args minus session-selection flags (reused on switch)
}

// PlanFirst turns the user's Claude args into a launch that csm can track.
func PlanFirst(args []string, projectDir string) Plan {
	var sel, val string
	fork := false
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-c" || a == "--continue":
			sel = "continue"
		case a == "-r" || a == "--resume":
			sel, val = "resume", ""
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				val = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--resume="):
			sel, val = "resume", strings.TrimPrefix(a, "--resume=")
		case a == "--session-id" && i+1 < len(args):
			sel, val = "session-id", args[i+1]
			i++
		case strings.HasPrefix(a, "--session-id="):
			sel, val = "session-id", strings.TrimPrefix(a, "--session-id=")
		case a == "--fork-session":
			fork = true
		default:
			rest = append(rest, a)
		}
	}
	with := func(prefix ...string) []string {
		out := append(prefix, rest...)
		if fork {
			out = append(out, "--fork-session")
		}
		return out
	}
	p := Plan{Rest: rest}
	switch sel {
	case "session-id":
		p.ID, p.Args = val, with("--session-id", val)
	case "resume":
		switch {
		case val == "":
			p.Args = with("--resume")
		case IsID(val) && !fork:
			p.ID, p.Args = val, with("--resume", val)
		default: // a session name, or a fork that gets a new ID
			p.Args = with("--resume", val)
		}
	case "continue":
		if id, ok := Latest(projectDir); ok && !fork {
			p.ID, p.Args = id, with("--resume", id)
		} else {
			p.Args = with("--continue")
		}
	default:
		p.ID = NewID()
		p.Args = with("--session-id", p.ID)
	}
	return p
}

// NextArgs is the launch for the next account: resume the tracked session,
// start it fresh under the same ID if it was never written, or open the
// picker when the session is unknown.
func NextArgs(projectDir, id string, rest []string) []string {
	switch {
	case id == "":
		return append([]string{"--resume"}, rest...)
	case Exists(projectDir, id):
		return append([]string{"--resume", id}, rest...)
	default:
		return append([]string{"--session-id", id}, rest...)
	}
}

// SetOwner marks account/org as the owner of session id, the way Claude Code
// records it ({"type":"session-owner",...} lines in the transcript). Since
// 2.1.34x, Claude Code stops a session resumed on another account with an
// "This session belongs to another account" dialog (at least when it moves
// into an organization account), which nobody may be there to answer after a
// switch at the limit. The newest record wins, so appending one moves the
// session to the account csm continues on. It does nothing if the transcript
// does not exist.
func SetOwner(dir, id, account, org string) error {
	path := filepath.Join(dir, id+".jsonl")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	b, err := json.Marshal(map[string]string{
		"type": "session-owner", "accountUuid": account, "organizationUuid": org,
		"via": "login", "sessionId": id,
	})
	if err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
