// Package runner launches Claude Code on a profile, watches its usage and
// offers to continue the conversation on another account when it runs out.
package runner

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"claude-subscription-manager/internal/claudejson"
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
	// LimitPoll is how often csm checks whether Claude hit the limit (0 → 1s).
	LimitPoll time.Duration
	// Mode overrides the registry's mode for this run ("" → Reg.ModeOrDefault()).
	Mode string
	// Session is the conversation csm drives; exported to Claude as CSM_SESSION.
	Session string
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
		if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") && !strings.HasPrefix(kv, "CSM_PROFILE=") && !strings.HasPrefix(kv, "CSM_SESSION=") && !strings.HasPrefix(kv, "CSM_SWITCH=") {
			out = append(out, kv)
		}
	}
	if !r.Reg.IsPrimary(name) {
		out = append(out, "CLAUDE_CONFIG_DIR="+r.P.ProfileDir(name))
	}
	out = append(out, "CSM_PROFILE="+name)
	if r.Session != "" {
		out = append(out, "CSM_SESSION="+r.Session)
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
// rotation off. Pass "" before a run has an account. Accounts without a paid
// plan are left out, and so is a profile logged in to an account another
// profile in the pool already uses (same limit, nothing to gain).
func (r Runner) pool(first string) []usage.Candidate {
	all := r.Candidates()
	taken := map[string]bool{}
	for _, cand := range all {
		if cand.Name == first && cand.Usage.Account != "" {
			taken[cand.Usage.Account] = true
		}
	}
	var c []usage.Candidate
	for _, cand := range all {
		if cand.Name != first {
			if !r.Reg.Rotates(cand.Name) || cand.Usage.Inactive {
				continue
			}
			if acc := cand.Usage.Account; acc != "" {
				if taken[acc] {
					continue
				}
				taken[acc] = true
			}
		}
		c = append(c, cand)
	}
	return c
}

func (r Runner) mode() string {
	if r.Mode != "" {
		return r.Mode
	}
	return r.Reg.ModeOrDefault()
}

// pick is the best account other than current: by urgency score in
// balancear, by soonest weekly reset in rodízio.
func (r Runner) pick(c []usage.Candidate, current string, now time.Time) (usage.Candidate, bool) {
	if r.mode() == registry.ModeBalance {
		if b := usage.Balance(c, []string{current}, r.Reg.WarnThreshold, now); len(b) > 0 {
			return b[0], true
		}
		return usage.Candidate{}, false
	}
	return usage.Next(c, current, r.Reg.WarnThreshold, now)
}

// Launch runs Claude Code on one profile and returns its exit code.
func (r Runner) Launch(name string, args []string) (int, error) {
	code, _, err := r.launch(name, args, nil)
	return code, err
}

// launch runs Claude Code on one profile. When Claude hits the usage limit it
// calls onLimit with the session in use; a non-empty result closes Claude and
// comes back as next, so the caller can continue there. With onLimit set,
// `csm trocar` can also ask for a switch through the CSM_SWITCH file; that
// comes back as a manual next.
func (r Runner) launch(name string, args []string, onLimit *limitHandler) (code int, next nextAccount, err error) {
	if !r.Reg.Has(name) {
		return 1, next, fmt.Errorf("perfil %q não existe", name)
	}
	bin, err := exec.LookPath(r.ClaudeBin)
	if err != nil {
		return 1, next, fmt.Errorf("claude não encontrado no PATH; instale: https://claude.com/claude-code")
	}
	if onLimit != nil && hasSettings(args) {
		fmt.Fprintln(r.Out, "csm: --settings informado; troca automática ao bater o limite desligada.")
		onLimit = nil
	}
	var marker, switchFile string
	if onLimit != nil {
		if err := os.MkdirAll(r.P.LimitDir(), 0o700); err != nil {
			return 1, next, err
		}
		id := session.NewID()
		marker = filepath.Join(r.P.LimitDir(), id+".json")
		switchFile = filepath.Join(r.P.LimitDir(), id+".trocar")
		defer os.Remove(marker)
		defer os.Remove(switchFile)
		settings, err := hookSettings(marker)
		if err != nil {
			return 1, next, err
		}
		args = append([]string{"--settings", settings}, args...)
		if r.offersDelegation(name, args) {
			args = append([]string{"--append-system-prompt", orchestratorPrompt}, args...)
		}
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = r.env(name)
	if switchFile != "" {
		cmd.Env = append(cmd.Env, "CSM_SWITCH="+switchFile)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM) // Ctrl+C belongs to Claude, not csm
	defer signal.Stop(sig)

	if err := cmd.Start(); err != nil {
		return 1, next, err
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.watch(name, onLimit != nil, done) }()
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
	if onLimit != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next = r.watchLimit(cmd, marker, switchFile, onLimit, done)
		}()
	}
	err = cmd.Wait()
	close(done)
	wg.Wait()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), next, nil
	}
	if err != nil {
		return 1, next, err
	}
	return 0, next, nil
}

// watchLimit waits for a turn that ends on the limit. Each hit asks onLimit again, so an
// account that frees up is used on the next attempt. While every account is
// on the limit it wakes up at the time onLimit gave and asks again, so an
// unattended session moves on as soon as another account resets, unless
// Claude already went on by itself. A request in switchFile (from csm trocar)
// closes Claude for that account at once. It returns the account Claude was
// closed for, or a zero nextAccount if Claude exited on its own.
func (r Runner) watchLimit(cmd *exec.Cmd, marker, switchFile string, lim *limitHandler, done <-chan struct{}) nextAccount {
	t := time.NewTicker(r.limitPoll())
	defer t.Stop()
	var wakeAt time.Time // set while every account is on the limit
	var transcript string
	var limitAt time.Time // wall clock, to compare with transcript timestamps
	for {
		select {
		case <-done:
			return nextAccount{}
		case <-t.C:
		}
		target, manual := "", false
		if name := takeSwitch(switchFile); name != "" {
			if !r.Reg.Has(name) { // checked before closing Claude for it
				r.Notify("Claude: troca ignorada", fmt.Sprintf("O perfil %q não existe; a conversa segue nesta conta.", name))
				continue
			}
			target, manual = name, true
		} else if ev, ok := readMarker(marker); ok {
			_ = os.Remove(marker)
			if lim.seen != nil {
				lim.seen(ev.SessionID)
			}
			if !ev.limited() {
				wakeAt = time.Time{} // a turn ended fine: the account has room again
				continue
			}
			transcript, limitAt = ev.Transcript, time.Now()
			target, wakeAt = lim.hit(ev.SessionID)
		} else if !wakeAt.IsZero() && !r.Now().Before(wakeAt) {
			if transcript != "" && answeredSince(transcript, limitAt) {
				wakeAt = time.Time{} // Claude went on by itself (its own reset came first)
				continue
			}
			target, wakeAt = lim.wake()
		}
		if target == "" {
			continue
		}
		select {
		case <-done:
			return nextAccount{} // the user left while csm was checking the accounts
		default:
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
		return nextAccount{name: target, manual: manual}
	}
}

// watch warns once the account nears the limit. auto tells whether csm
// switches on its own when the limit comes (launch got a limit handler).
func (r Runner) watch(name string, auto bool, done <-chan struct{}) {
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
			now := r.Now()
			u := r.usageOf(name)
			eff := u.Effective(now)
			switch {
			case eff >= r.Reg.WarnThreshold && !warned:
				warned = true
				if r.claimWarning(name, u, now) {
					r.Notify("Claude: limite quase no fim", warnMsg(name, eff, auto, r.Reg.Rotates(name)))
				}
			case eff >= 0 && eff < r.Reg.WarnThreshold:
				warned = false
			}
		}
	}
}

// claimWarning reports whether this process should show the near-limit
// warning: one per account and limit window across every running csm, since
// each session on the account watches it. The first to create the marker
// file wins; on any other error it warns rather than stay silent.
func (r Runner) claimWarning(name string, u usage.Usage, now time.Time) bool {
	w := u.SevenDay
	if u.FiveHour.At(now) >= u.SevenDay.At(now) {
		w = u.FiveHour
	}
	key := now.Truncate(5 * time.Hour).Unix()
	if !w.ResetsAt.IsZero() {
		key = w.ResetsAt.Round(time.Minute).Unix() // resets_at jitters by microseconds
	}
	dir := r.P.WarnDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return true
	}
	if es, err := os.ReadDir(dir); err == nil {
		for _, e := range es {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > 8*24*time.Hour {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%s-%d", name, key)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false
	}
	if err == nil {
		_ = f.Close()
	}
	return true
}

func warnMsg(name string, pct float64, auto, rotates bool) string {
	switch {
	case auto && rotates:
		return fmt.Sprintf("Conta %s em %.0f%%. Ao bater o limite, o csm troca sozinho de conta e continua.", name, pct)
	case auto:
		return fmt.Sprintf("Conta %s em %.0f%%. Ela não tem rodízio: ao bater o limite, dê /exit para escolher se troca de conta.", name, pct)
	}
	return fmt.Sprintf("Conta %s em %.0f%%. Ao sair (/exit), o csm oferece continuar em outra conta.", name, pct)
}

func (r Runner) cwd() (string, error) {
	if r.Cwd != "" {
		return r.Cwd, nil
	}
	return os.Getwd()
}

func (r Runner) projectDir() (string, error) {
	cwd, err := r.cwd()
	if err != nil {
		return "", err
	}
	return session.ProjectDir(filepath.Join(r.P.PrimaryDir(), "projects"), cwd), nil
}

// carryTrust keeps the next account from stopping at the folder trust dialog,
// which nobody may be there to answer. A failure only means the dialog shows.
func (r Runner) carryTrust(from, to string) {
	cwd, err := r.cwd()
	if err == nil {
		err = claudejson.CopyTrust(r.P.ConfigJSON(from, r.Reg.IsPrimary(from)), r.P.ConfigJSON(to, r.Reg.IsPrimary(to)), cwd)
	}
	if err != nil {
		fmt.Fprintf(r.Out, "csm: não consegui copiar a confiança da pasta para %s (%v).\n", to, err)
	}
}

// moveSession records the account csm continues on as the owner of the
// conversation, so Claude Code resumes it there without asking whose it is.
// A failure only means Claude Code may ask.
func (r Runner) moveSession(projDir, id, to string) {
	if id == "" {
		return
	}
	account, org := claudejson.Account(r.P.ConfigJSON(to, r.Reg.IsPrimary(to)))
	if account == "" {
		return
	}
	if err := session.SetOwner(projDir, id, account, org); err != nil {
		fmt.Fprintf(r.Out, "csm: não consegui passar a conversa para %s (%v); o Claude pode perguntar de quem ela é.\n", to, err)
	}
}

// noAccountMsg tells which account in the pool comes back first.
func (r Runner) noAccountMsg(pool []usage.Candidate, now time.Time) string {
	if name, t, ok := usage.SoonestReset(pool, r.Reg.WarnThreshold, now); ok {
		return fmt.Sprintf("todas as contas no limite. Próximo reset: %s em %s", name, t.Local().Format("02/01 15:04"))
	}
	return "nenhuma outra conta disponível."
}

// retryAfter is how long an account that hit the limit stays out of the run.
const retryAfter = 10 * time.Minute

// pickNext chooses the account to continue on. An account that hit the limit
// in this run only counts again after retryAfter and a refresh with real data.
// The cache may be stale, and limits it doesn't show (per model, for one) would
// otherwise bounce the conversation between full accounts forever.
func (r Runner) pickNext(first, current string, hit map[string]time.Time, out io.Writer) ([]usage.Candidate, usage.Candidate, bool) {
	now := r.Now()
	fresh := map[string]bool{}
	for n, at := range hit {
		if n != current && now.Sub(at) >= retryAfter && r.canRefresh(n) && r.Refresh(n) == nil {
			fresh[n] = true
		}
	}
	candidates := func() []usage.Candidate {
		return slices.DeleteFunc(r.pool(first), func(c usage.Candidate) bool {
			_, wasHit := hit[c.Name]
			return wasHit && c.Name != current && !fresh[c.Name]
		})
	}
	cands := candidates()
	next, ok := r.pick(cands, current, now)
	if ok && !fresh[next.Name] && r.canRefresh(next.Name) {
		// Confirm the target really has room before using it.
		fmt.Fprintf(out, "csm: conferindo uso de %s...\n", next.Name)
		if err := r.Refresh(next.Name); err == nil {
			cands = candidates()
			next, ok = r.pick(cands, current, now)
		}
	}
	return cands, next, ok
}

// limitTarget decides what happens while Claude sits on the limit: the account
// to close it for, or "" to leave it open. Leaving an account with rotation
// off needs the user's yes, because its context would reach another account,
// and csm can only ask once Claude gave the terminal back. With no account
// free it also says when to look again (zero: don't). quiet skips the
// notification, for the retries.
func (r Runner) limitTarget(first, current string, hit map[string]time.Time, quiet bool) (string, time.Time) {
	const title = "Claude: limite atingido"
	if !r.Reg.Rotates(current) {
		if !quiet {
			r.Notify(title, fmt.Sprintf("Conta %s sem rodízio. Dê /exit para escolher se troca de conta.", current))
		}
		return "", time.Time{}
	}
	cands, next, ok := r.pickNext(first, current, hit, io.Discard)
	if !ok {
		at := r.nextTry(first, current, hit)
		if !quiet {
			r.Notify(title, r.noAccountMsg(cands, r.Now())+". O csm troca sozinho quando ela voltar.")
		}
		return "", at
	}
	if quiet {
		r.Notify("Claude: conta liberada", fmt.Sprintf("Continuando a conversa em %s.", next.Name))
	}
	return next.Name, time.Time{}
}

const (
	minTry      = 2 * time.Minute  // never look again sooner than this
	fallbackTry = 30 * time.Minute // when no reset time is known
	resetSlack  = time.Minute      // the server may lag the advertised reset
)

// nextTry is when to look for a free account again while every one is on the
// limit: just after the soonest reset among the other accounts, or when an
// account that hit the limit in this run (and whose cache shows no limit, so
// no reset time) may be tried again.
func (r Runner) nextTry(first, current string, hit map[string]time.Time) time.Time {
	now := r.Now()
	others := slices.DeleteFunc(r.pool(first), func(c usage.Candidate) bool { return c.Name == current })
	var at time.Time
	if _, reset, ok := usage.SoonestReset(others, r.Reg.WarnThreshold, now); ok {
		at = reset.Add(resetSlack)
	}
	for _, c := range others {
		h, wasHit := hit[c.Name]
		if !wasHit || c.Usage.Effective(now) >= r.Reg.WarnThreshold {
			continue
		}
		if t := h.Add(retryAfter); at.IsZero() || t.Before(at) {
			at = t
		}
	}
	if at.IsZero() {
		at = now.Add(fallbackTry)
	}
	if min := now.Add(minTry); at.Before(min) {
		at = min
	}
	return at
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
	first, ok := r.pick(pool, "", now)
	if !ok {
		i := slices.IndexFunc(pool, func(c usage.Candidate) bool { return !c.Usage.Known })
		if i < 0 {
			fmt.Fprintln(r.Out, "csm: "+r.noAccountMsg(pool, now))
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
	defer r.warnRunning()
	id, launchArgs := plan.ID, plan.Args
	current := first
	hit := map[string]time.Time{}
	for {
		r.Session = id
		limited := false
		started := time.Now()
		code, next, err := r.launch(current, launchArgs, &limitHandler{
			seen: func(sessionID string) {
				if sessionID != "" { // the hook knows best: /clear starts a new one
					id = sessionID
				}
			},
			hit: func(string) (string, time.Time) {
				limited = true
				hit[current] = r.Now()
				return r.limitTarget(first, current, hit, false)
			},
			wake: func() (string, time.Time) { return r.limitTarget(first, current, hit, true) },
		})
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
		if next.manual {
			fmt.Fprintf(r.Out, "csm: trocando de %s para %s (pedido seu).\n", current, next.name)
			r.carryTrust(current, next.name)
			r.moveSession(projDir, id, next.name)
			current, first = next.name, next.name // the user's pick leads the rest of the run
			launchArgs = session.NextArgs(projDir, id, plan.Rest)
			continue
		}
		if target := next.name; target != "" {
			fmt.Fprintf(r.Out, "csm: conta %s bateu o limite; continuando em %s.\n", current, target)
			r.carryTrust(current, target)
			r.moveSession(projDir, id, target)
			current = target
			launchArgs = continueArgs(projDir, id, plan.Rest, r.resumePrompt(id))
			continue
		}
		now := r.Now()
		cur := r.usageOf(current).Effective(now)
		if !limited && cur < r.Reg.WarnThreshold {
			return code, nil
		}
		cands, cand, ok := r.pickNext(first, current, hit, r.Out)
		if !ok {
			fmt.Fprintln(r.Out, "csm: "+r.noAccountMsg(cands, now))
			return code, nil
		}
		state := fmt.Sprintf("em %.0f%%", cur)
		if limited {
			state = "bateu o limite"
		}
		q := fmt.Sprintf("Conta %s %s. Trocar para %s (%.0f%%) e continuar a conversa? [S/n] ",
			current, state, cand.Name, cand.Usage.Effective(now))
		if !r.Prompt(q) {
			return code, nil
		}
		r.carryTrust(current, cand.Name)
		r.moveSession(projDir, id, cand.Name)
		current = cand.Name
		if id == "" {
			fmt.Fprintln(r.Out, "csm: não deu para saber qual conversa era a deste terminal; escolha na lista.")
		}
		if limited {
			launchArgs = continueArgs(projDir, id, plan.Rest, r.resumePrompt(id))
		} else {
			launchArgs = session.NextArgs(projDir, id, plan.Rest)
		}
	}
}
