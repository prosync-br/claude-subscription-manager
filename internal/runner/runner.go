// Package runner launches Claude Code on a profile, watches its usage and
// offers to continue the conversation on another account when it runs out.
package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/refresh"
	"claude-subscription-manager/internal/registry"
	"claude-subscription-manager/internal/session"
	"claude-subscription-manager/internal/usage"
)

type Runner struct {
	P         paths.Paths
	Reg       registry.Registry
	ClaudeBin string
	Notify    func(title, msg string)
	Prompt    func(question string) bool
	Now       func() time.Time
	Out       io.Writer
	Poll      time.Duration // 0 → Reg.PollSeconds

	// Refresh updates a profile's usage cache (nil disables refreshing).
	Refresh func(name string) error
	// LoggedIn filters which profiles may be refreshed (nil → all).
	LoggedIn func(name string) bool
	// StaleAfter is how old usage data may be before Auto refreshes it (0 → 1h).
	StaleAfter time.Duration
	// Cwd is the working dir Claude runs in ("" → current dir).
	Cwd string
}

// RefreshProfile drives Claude Code's /usage for one profile in a pseudo-terminal.
func (r Runner) RefreshProfile(name string) error {
	bin, err := exec.LookPath(r.ClaudeBin)
	if err != nil {
		return err
	}
	return refresh.Run(refresh.Options{
		Bin:      bin,
		Env:      r.env(name),
		Dir:      r.P.RefreshDir(),
		JSONPath: r.P.ConfigJSON(name, r.Reg.IsPrimary(name)),
		Timeout:  45 * time.Second,
	})
}

// RefreshAll refreshes profiles in parallel; result maps name → error (nil on success).
func (r Runner) RefreshAll(names []string) map[string]error {
	out := map[string]error{}
	if r.Refresh == nil {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			err := r.Refresh(n)
			mu.Lock()
			out[n] = err
			mu.Unlock()
		}(n)
	}
	wg.Wait()
	return out
}

func (r Runner) stale(u usage.Usage, now time.Time) bool {
	if !u.Known {
		return true
	}
	after := r.StaleAfter
	if after <= 0 {
		after = time.Hour
	}
	return now.Sub(u.FetchedAt) > after
}

func (r Runner) canRefresh(name string) bool {
	return r.Refresh != nil && (r.LoggedIn == nil || r.LoggedIn(name))
}

func (r Runner) refreshStale() {
	now := r.Now()
	var names []string
	for _, c := range r.pool("") {
		if r.stale(c.Usage, now) && r.canRefresh(c.Name) {
			names = append(names, c.Name)
		}
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(r.Out, "csm: atualizando uso de %s...\n", strings.Join(names, ", "))
	for n, err := range r.RefreshAll(names) {
		if err != nil {
			fmt.Fprintf(r.Out, "csm: não consegui atualizar %s (%v); usando dados antigos.\n", n, err)
		}
	}
}

func (r Runner) env(name string) []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			out = append(out, kv)
		}
	}
	if !r.Reg.IsPrimary(name) {
		out = append(out, "CLAUDE_CONFIG_DIR="+r.P.ProfileDir(name))
	}
	return out
}

func (r Runner) usageOf(name string) usage.Usage {
	return usage.Read(r.P.ConfigJSON(name, r.Reg.IsPrimary(name)))
}

func (r Runner) Candidates() []usage.Candidate {
	var c []usage.Candidate
	for _, n := range r.Reg.All() {
		c = append(c, usage.Candidate{Name: n, Usage: r.usageOf(n)})
	}
	return c
}

// pool is the accounts csm may pick on its own: those with rotation on, plus
// first (the account this run started on), which stays eligible even with
// rotation off. Pass "" before a run has an account.
func (r Runner) pool(first string) []usage.Candidate {
	var c []usage.Candidate
	for _, cand := range r.Candidates() {
		if r.Reg.Rotates(cand.Name) || cand.Name == first {
			c = append(c, cand)
		}
	}
	return c
}

// Launch runs Claude Code on one profile and returns its exit code.
func (r Runner) Launch(name string, args []string) (int, error) {
	if !r.Reg.Has(name) {
		return 1, fmt.Errorf("perfil %q não existe", name)
	}
	bin, err := exec.LookPath(r.ClaudeBin)
	if err != nil {
		return 1, fmt.Errorf("claude não encontrado no PATH; instale: https://claude.com/claude-code")
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = r.env(name)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM) // Ctrl+C belongs to Claude, not csm
	defer signal.Stop(sig)

	if err := cmd.Start(); err != nil {
		return 1, err
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.watch(name, done) }()
	go func() {
		defer wg.Done()
		for {
			select {
			case s := <-sig:
				if s == syscall.SIGTERM {
					_ = cmd.Process.Signal(s)
				}
			case <-done:
				return
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	wg.Wait()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func (r Runner) watch(name string, done <-chan struct{}) {
	every := r.Poll
	if every <= 0 {
		sec := r.Reg.PollSeconds
		if sec <= 0 {
			sec = 30
		}
		every = time.Duration(sec) * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	warned := false
	for {
		select {
		case <-done:
			return
		case <-t.C:
			eff := r.usageOf(name).Effective(r.Now())
			switch {
			case eff >= r.Reg.WarnThreshold && !warned:
				warned = true
				r.Notify("Claude: limite quase no fim",
					fmt.Sprintf("Conta %s em %.0f%%. Ao sair (/exit), o csm oferece continuar em outra conta.", name, eff))
			case eff >= 0 && eff < r.Reg.WarnThreshold:
				warned = false
			}
		}
	}
}

func (r Runner) projectDir() (string, error) {
	cwd := r.Cwd
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return "", err
		}
	}
	return session.ProjectDir(filepath.Join(r.P.PrimaryDir(), "projects"), cwd), nil
}

// reportNoAccount tells which account in the pool comes back first.
func (r Runner) reportNoAccount(pool []usage.Candidate, now time.Time) {
	if name, t, ok := usage.SoonestReset(pool, r.Reg.WarnThreshold, now); ok {
		fmt.Fprintf(r.Out, "csm: todas as contas no limite. Próximo reset: %s em %s\n", name, t.Local().Format("02/01 15:04"))
	} else {
		fmt.Fprintln(r.Out, "csm: nenhuma outra conta disponível.")
	}
}

// Auto opens the rotating account whose weekly tokens expire first and, when
// it runs out, offers to continue the same conversation on the next one.
func (r Runner) Auto(args []string) (int, error) {
	projDir, err := r.projectDir()
	if err != nil {
		return 1, err
	}
	plan := session.PlanFirst(args, projDir)

	r.refreshStale()
	now := r.Now()
	pool := r.pool("")
	if len(pool) == 0 {
		return 1, errors.New("nenhuma conta com rodízio ligado; use csm use <nome> ou csm rodizio <nome> on")
	}
	first, ok := usage.Next(pool, "", r.Reg.WarnThreshold, now)
	if !ok {
		i := slices.IndexFunc(pool, func(c usage.Candidate) bool { return !c.Usage.Known })
		if i < 0 {
			r.reportNoAccount(pool, now)
			return 1, nil
		}
		first = pool[i]
		fmt.Fprintf(r.Out, "csm: uso das contas desconhecido; abrindo %s sem troca automática confiável.\n", first.Name)
	}
	return r.drive(first.Name, plan, projDir)
}

// Use opens the named account, whatever its rotation flag, and offers the
// same switch as Auto when it runs out. One-shot commands run as they are:
// they have no conversation to carry over.
func (r Runner) Use(name string, args []string) (int, error) {
	if !r.Reg.Has(name) {
		return 1, fmt.Errorf("perfil %q não existe", name)
	}
	if oneShot(args) {
		return r.Launch(name, args)
	}
	projDir, err := r.projectDir()
	if err != nil {
		return 1, err
	}
	return r.drive(name, session.PlanFirst(args, projDir), projDir)
}

// oneShot reports args that don't open a conversation: print mode, help,
// version, or a leading positional (subcommand or prompt), which
// --session-id placed before it would break.
func oneShot(args []string) bool {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return true
	}
	return slices.ContainsFunc(args, func(a string) bool {
		switch a {
		case "-p", "--print", "-h", "--help", "-v", "--version":
			return true
		}
		return false
	})
}

// drive runs the conversation on first and keeps it going across accounts.
// Only the pool for first is offered: rotating accounts and first itself.
func (r Runner) drive(first string, plan session.Plan, projDir string) (int, error) {
	id, launchArgs := plan.ID, plan.Args
	current := first
	for {
		started := time.Now()
		code, err := r.Launch(current, launchArgs)
		if err != nil {
			return code, err
		}
		if id == "" {
			// Picker or named resume: the session is the one this run touched,
			// but only if exactly one changed (other terminals may be active).
			if changed := session.ChangedSince(projDir, started); len(changed) == 1 {
				id = changed[0]
			}
		}
		now := r.Now()
		cur := r.usageOf(current).Effective(now)
		if cur < r.Reg.WarnThreshold {
			return code, nil
		}
		cands := r.pool(first)
		next, ok := usage.Next(cands, current, r.Reg.WarnThreshold, now)
		if ok && r.canRefresh(next.Name) {
			// Confirm the target really has room before offering it.
			fmt.Fprintf(r.Out, "csm: conferindo uso de %s...\n", next.Name)
			if err := r.Refresh(next.Name); err == nil {
				cands = r.pool(first)
				next, ok = usage.Next(cands, current, r.Reg.WarnThreshold, now)
			}
		}
		if !ok {
			r.reportNoAccount(cands, now)
			return code, nil
		}
		q := fmt.Sprintf("Conta %s em %.0f%%. Trocar para %s (%.0f%%) e continuar a conversa? [S/n] ",
			current, cur, next.Name, next.Usage.Effective(now))
		if !r.Prompt(q) {
			return code, nil
		}
		current = next.Name
		if id == "" {
			fmt.Fprintln(r.Out, "csm: não deu para saber qual conversa era a deste terminal; escolha na lista.")
		}
		launchArgs = session.NextArgs(projDir, id, plan.Rest)
	}
}
