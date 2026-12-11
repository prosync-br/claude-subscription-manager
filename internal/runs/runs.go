// Package runs keeps the state of csm delegar runs on disk, so a run outlives
// the Claude session that started it and anyone can pick up its report.
package runs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	Running   = "running"
	Done      = "done"
	Delivered = "delivered"
	Cancelled = "cancelled"
)

// Meta is one run's state (meta.json).
type Meta struct {
	ID        string    `json:"did"`
	PID       int       `json:"pid"`
	Origin    string    `json:"origin"`
	Session   string    `json:"session,omitempty"`
	Cwd       string    `json:"cwd"`
	Paths     []string  `json:"paths,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	State     string    `json:"state"`
	ExitCode  int       `json:"exitCode"`
}

// Store is the folder with one subfolder per run.
type Store struct{ Dir string }

func (s Store) path(id, name string) string { return filepath.Join(s.Dir, id, name) }
func (s Store) lockPath(id string) string   { return s.path(id, "lock") }

// validID: a run id names one folder inside the store, nothing else.
func validID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}
func (s Store) MetaPath(id string) string    { return s.path(id, "meta.json") }
func (s Store) ReportPath(id string) string  { return s.path(id, "relatorio.md") }
func (s Store) TaskPath(id string) string    { return s.path(id, "tarefa.md") }
func (s Store) OptionsPath(id string) string { return s.path(id, "opcoes.json") }
func (s Store) LogPath(id string) string     { return s.path(id, "log") }

// WriteFile writes through a temp file and a rename, so readers never see
// half a file.
func WriteFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s Store) Create(m Meta) error {
	if !validID(m.ID) {
		return fmt.Errorf("id de delegação inválido %q", m.ID)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, m.ID), 0o700); err != nil {
		return err
	}
	return s.Save(m)
}

func (s Store) Save(m Meta) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(s.MetaPath(m.ID), append(b, '\n'))
}

// Load reads a run's meta. Its id is the folder's name, whatever meta.json
// says, so Update writes back to the same folder.
func (s Store) Load(id string) (Meta, error) {
	var m Meta
	if !validID(id) {
		return m, fmt.Errorf("delegação %q não encontrada", id)
	}
	b, err := os.ReadFile(s.MetaPath(id))
	if err != nil {
		return m, fmt.Errorf("delegação %q não encontrada", id)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("delegação %q: meta.json inválido: %w", id, err)
	}
	m.ID = id
	return m, nil
}

// Update loads, changes and saves a run's meta.
func (s Store) Update(id string, f func(*Meta)) error {
	m, err := s.Load(id)
	if err != nil {
		return err
	}
	f(&m)
	return s.Save(m)
}

// List is every readable run, oldest first.
func (s Store) List() []Meta {
	entries, _ := os.ReadDir(s.Dir)
	var out []Meta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if m, err := s.Load(e.Name()); err == nil {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// Ready reports a run whose report can be read now: it finished, or its
// process is gone (then Result builds an ERRO report from the log).
func (s Store) Ready(m Meta) bool {
	return m.State != Running || !s.Live(m.ID)
}

// Pending lists the session's runs not yet delivered, oldest first.
func (s Store) Pending(session string) []Meta {
	var out []Meta
	if session == "" {
		return out
	}
	for _, m := range s.List() {
		if m.Session == session && (m.State == Running || m.State == Done) {
			out = append(out, m)
		}
	}
	return out
}

// Running lists runs in cwd whose process still lives.
func (s Store) Running(cwd string) []Meta {
	var out []Meta
	for _, m := range s.List() {
		if m.Cwd == cwd && m.State == Running && s.Live(m.ID) {
			out = append(out, m)
		}
	}
	return out
}

// Cleanup deletes delivered or cancelled runs older than age (their folders:
// List takes ids from folder names).
func (s Store) Cleanup(now time.Time, age time.Duration) {
	for _, m := range s.List() {
		if (m.State == Delivered || m.State == Cancelled) && now.Sub(m.StartedAt) > age && validID(m.ID) {
			_ = os.RemoveAll(filepath.Join(s.Dir, m.ID))
		}
	}
}

// Result is the run's report and exit code. A run that stopped without a
// report gets an ERRO report with the end of its log.
func (s Store) Result(m Meta) (string, int) {
	if b, err := os.ReadFile(s.ReportPath(m.ID)); err == nil {
		return clean(string(b)), m.ExitCode
	}
	return "csm delegar: ERRO\nerro: a delegação parou sem relatório. Fim do log:\n" + clean(tail(s.LogPath(m.ID), 20)) + "\n", 1
}

// clean drops what a terminal would act on instead of print: control
// characters but tab and newline (ESC opens escape sequences, BEL ends OSC
// ones), DEL, C1 controls, invalid UTF-8, and the bidi embeddings, overrides
// and isolates that make text read in another order. Reports carry model
// text and output of commands it ran.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f, r == utf8.RuneError,
			r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
}

func tail(path string, n int) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// Wait blocks until the run leaves the running state or its process ends
// (exited closed; with exited nil, the run's lock is free), and returns the
// latest meta.
func (s Store) Wait(id string, exited <-chan struct{}, poll time.Duration) (Meta, error) {
	for {
		m, err := s.Load(id)
		if err != nil || m.State != Running {
			return m, err
		}
		gone := false
		if exited != nil {
			select {
			case <-exited:
				gone = true
			default:
			}
		} else {
			gone = !s.Live(id)
		}
		if gone {
			return s.Load(id)
		}
		time.Sleep(poll)
	}
}

// kill is syscall.Kill; tests replace it.
var kill = syscall.Kill

// Cancel stops a running run's whole process group and marks it cancelled.
// Only a live run is signalled: a dead one's pid may belong to another
// process by now.
func (s Store) Cancel(id string) error {
	m, err := s.Load(id)
	if err != nil {
		return err
	}
	if m.State != Running {
		return fmt.Errorf("delegação %s não está rodando (%s)", id, m.State)
	}
	if m.PID > 0 && s.Live(id) {
		_ = kill(-m.PID, syscall.SIGTERM)
	}
	return s.Update(id, func(m *Meta) { m.State = Cancelled })
}

// LockFD is where Spawn puts the run's lock in the child (its first extra
// file). The child should mark it close-on-exec, so processes it starts don't
// keep the run "live" after it ends.
const LockFD = 3

// Hold takes the run's lock; take it before Create, so the run is live as
// soon as it shows up. The run's process keeps it (Spawn hands it over) until
// it ends, however it ends; the system frees it then. Unlike a pid, it never
// passes to an unrelated process after a crash or a reboot.
func (s Store) Hold(id string) (*os.File, error) {
	if !validID(id) {
		return nil, fmt.Errorf("id de delegação inválido %q", id)
	}
	if err := os.MkdirAll(filepath.Join(s.Dir, id), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.lockPath(id), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Live reports whether the run's process still runs: someone holds its lock.
func (s Store) Live(id string) bool {
	if !validID(id) {
		return false
	}
	f, err := os.Open(s.lockPath(id))
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return false
	}
	return errors.Is(err, syscall.EWOULDBLOCK)
}

// Spawn starts a detached process in its own session and process group, so
// closing the Claude (or terminal) that called csm doesn't stop it. Output
// goes to logPath. lock (from Hold, may be nil) becomes the child's LockFD;
// the caller may close its own copy once Spawn returns. exited is closed when
// the process ends; csm reaps it, so it never lingers as a zombie.
func Spawn(exe string, args, env []string, dir, logPath string, lock *os.File) (int, <-chan struct{}, error) {
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, nil, err
	}
	defer logf.Close()
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return 0, nil, err
	}
	defer devnull.Close()
	cmd := exec.Command(exe, args...)
	cmd.Env, cmd.Dir = env, dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
	}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return cmd.Process.Pid, done, nil
}
