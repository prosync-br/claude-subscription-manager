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

func (s Store) path(id, name string) string  { return filepath.Join(s.Dir, id, name) }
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

func (s Store) Load(id string) (Meta, error) {
	var m Meta
	b, err := os.ReadFile(s.MetaPath(id))
	if err != nil {
		return m, fmt.Errorf("delegação %q não encontrada", id)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("delegação %q: meta.json inválido: %w", id, err)
	}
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
	if m.State != Running {
		return true
	}
	return m.PID > 0 && !Alive(m.PID)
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
		if m.Cwd == cwd && m.State == Running && Alive(m.PID) {
			out = append(out, m)
		}
	}
	return out
}

// Cleanup deletes delivered or cancelled runs older than age.
func (s Store) Cleanup(now time.Time, age time.Duration) {
	for _, m := range s.List() {
		if (m.State == Delivered || m.State == Cancelled) && now.Sub(m.StartedAt) > age {
			_ = os.RemoveAll(filepath.Join(s.Dir, m.ID))
		}
	}
}

// Result is the run's report and exit code. A run that stopped without a
// report gets an ERRO report with the end of its log.
func (s Store) Result(m Meta) (string, int) {
	if b, err := os.ReadFile(s.ReportPath(m.ID)); err == nil {
		return string(b), m.ExitCode
	}
	return "csm delegar: ERRO\nerro: a delegação parou sem relatório. Fim do log:\n" + tail(s.LogPath(m.ID), 20) + "\n", 1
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
// (exited closed; with exited nil, the meta's pid is gone), and returns the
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
			gone = m.PID > 0 && !Alive(m.PID)
		}
		if gone {
			return s.Load(id)
		}
		time.Sleep(poll)
	}
}

// Cancel stops a running run's whole process group and marks it cancelled.
func (s Store) Cancel(id string) error {
	m, err := s.Load(id)
	if err != nil {
		return err
	}
	if m.State != Running {
		return fmt.Errorf("delegação %s não está rodando (%s)", id, m.State)
	}
	if Alive(m.PID) {
		_ = syscall.Kill(-m.PID, syscall.SIGTERM)
	}
	return s.Update(id, func(m *Meta) { m.State = Cancelled })
}

// Alive reports whether pid is a running process.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Spawn starts a detached process in its own session and process group, so
// closing the Claude (or terminal) that called csm doesn't stop it. Output
// goes to logPath. exited is closed when it ends; csm reaps it, so it never
// lingers as a zombie that Alive would still see.
func Spawn(exe string, args, env []string, dir, logPath string) (int, <-chan struct{}, error) {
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
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return cmd.Process.Pid, done, nil
}
