// Package delegate runs a self-contained task on another account (worker),
// checks it on yet another one (validator) and reports back in a few lines.
package delegate

import (
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"claude-subscription-manager/internal/runs"
)

// Claims lists the folders live delegations are working on in one project,
// so two of them never edit the same files. A short flock guards the file.
type Claims struct {
	File string
	Poll time.Duration
	Live func(run string) bool // whether the run that made a claim still runs
}

// claim is one run's folders. Claims written before runs had locks name only
// a pid; their Run is empty and they count as dead.
type claim struct {
	Run   string   `json:"run"`
	Paths []string `json:"paths"`
}

// ClaimsFor is the claims file of the project folder cwd; live tells which
// runs still run (runs.Store.Live).
func ClaimsFor(dir, cwd string, live func(run string) bool) Claims {
	sum := sha1.Sum([]byte(cwd))
	return Claims{File: filepath.Join(dir, fmt.Sprintf("claims-%x.json", sum[:6])), Poll: 2 * time.Second, Live: live}
}

// Take waits until no live claim overlaps paths (none = the whole folder),
// then records run's claim. onWait is called once if it has to wait.
func (c Claims) Take(run string, paths []string, onWait func(path string)) (func(), error) {
	want := normalize(paths)
	warned := false
	for {
		conflict := ""
		err := c.edit(func(cs []claim) []claim {
			for _, have := range cs {
				for _, p := range have.Paths {
					for _, w := range want {
						if conflict == "" && overlaps(p, w) {
							conflict = w
						}
					}
				}
			}
			if conflict != "" {
				return cs
			}
			return append(cs, claim{Run: run, Paths: want})
		})
		if err != nil {
			return nil, err
		}
		if conflict == "" {
			return func() {
				_ = c.edit(func(cs []claim) []claim {
					return slices.DeleteFunc(cs, func(x claim) bool { return x.Run == run })
				})
			}, nil
		}
		if !warned && onWait != nil {
			onWait(conflict)
			warned = true
		}
		time.Sleep(c.Poll)
	}
}

// Others lists the paths claimed by live delegations other than run.
func (c Claims) Others(run string) []string {
	var out []string
	_ = c.edit(func(cs []claim) []claim {
		for _, x := range cs {
			if x.Run != run {
				out = append(out, x.Paths...)
			}
		}
		return cs
	})
	return out
}

// edit runs f on the live claims under the lock and saves what it returns.
func (c Claims) edit(f func([]claim) []claim) error {
	if err := os.MkdirAll(filepath.Dir(c.File), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(c.File+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	var cs []claim
	if b, err := os.ReadFile(c.File); err == nil {
		_ = json.Unmarshal(b, &cs)
	}
	cs = slices.DeleteFunc(cs, func(x claim) bool { return x.Run == "" || !c.Live(x.Run) })
	b, err := json.Marshal(f(cs))
	if err != nil {
		return err
	}
	return runs.WriteFile(c.File, b)
}

// normalize cleans paths relative to the project; none means the whole folder.
func normalize(paths []string) []string {
	var out []string
	for _, p := range paths {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		out = append(out, filepath.ToSlash(filepath.Clean(p)))
	}
	if len(out) == 0 {
		return []string{"."}
	}
	return out
}

func overlaps(a, b string) bool {
	return a == "." || b == "." || a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// within reports whether file (relative to the project) is under one of paths.
func within(file string, paths []string) bool {
	for _, p := range normalize(paths) {
		if p == "." || file == p || strings.HasPrefix(file, p+"/") {
			return true
		}
	}
	return false
}
