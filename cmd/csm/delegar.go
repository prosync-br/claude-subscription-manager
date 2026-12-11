package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"claude-subscription-manager/internal/claudejson"
	"claude-subscription-manager/internal/delegate"
	"claude-subscription-manager/internal/runs"
	"claude-subscription-manager/internal/session"
)

const delegarHelp = `uso: csm delegar "<tarefa>" | --arquivo <f> | -   [--pastas a,b] [--permitir "Bash(go test *)"]...
         [--conta X] [--rodadas N] [--model M] [--model-validador M] [--dsp] [--sem-validar] [--sem-context-mode]
     csm delegar --aguardar <id> | --relatorio <id> | --lista | --cancelar <id> | --stats`

var contextModeInstall = []string{
	"/plugin marketplace add mksglu/claude-context-mode",
	"/plugin install context-mode@context-mode",
}

func installLines(indent string) string {
	return indent + strings.Join(contextModeInstall, "\n"+indent)
}

type delegarCmd struct {
	task, file string
	stdin      bool
	noCM       bool
	opts       delegate.Options
	action     string // "" (start), stats, list, aguardar, relatorio, cancelar, executar
	id         string
}

func parseDelegar(args []string) (delegarCmd, error) {
	c := delegarCmd{opts: delegate.Options{Rounds: 2, ValidatorModel: "sonnet"}}
	bad := errors.New(delegarHelp)
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		var v string
		ok := true
		switch a {
		case "--pastas":
			v, ok = next()
			c.opts.Paths = splitList(v)
		case "--permitir":
			v, ok = next()
			c.opts.Allow = append(c.opts.Allow, allowRule(v)...)
		case "--conta":
			c.opts.Account, ok = next()
		case "--rodadas":
			if v, ok = next(); ok {
				n, err := strconv.Atoi(v)
				ok = err == nil && n >= 0
				c.opts.Rounds = n
			}
		case "--model":
			c.opts.Model, ok = next()
		case "--model-validador":
			c.opts.ValidatorModel, ok = next()
		case "--dsp":
			c.opts.DSP = true
		case "--sem-validar":
			c.opts.NoValidate = true
		case "--sem-context-mode":
			c.noCM = true
		case "--arquivo":
			c.file, ok = next()
		case "-":
			c.stdin = true
		case "--stats":
			c.action = "stats"
		case "--lista":
			c.action = "list"
		case "--aguardar", "--relatorio", "--cancelar", "--executar":
			c.action = strings.TrimPrefix(a, "--")
			c.id, ok = next()
		default:
			if strings.HasPrefix(a, "-") || c.task != "" {
				return c, bad
			}
			c.task = a
		}
		if !ok {
			return c, bad
		}
	}
	sources := 0
	for _, s := range []bool{c.task != "", c.file != "", c.stdin} {
		if s {
			sources++
		}
	}
	if (c.action == "" && sources != 1) || (c.action != "" && sources != 0) {
		return c, bad
	}
	return c, nil
}

// allowRule turns an exact Bash rule into that command with or without
// arguments ("Bash(sh test.sh)" alone misses "sh test.sh -v"), and ctx_*
// into the context-mode tool's full name.
func allowRule(r string) []string {
	if strings.HasPrefix(r, "ctx_") { // shorthand for a context-mode tool
		return []string{delegate.CtxTool(r)}
	}
	if strings.HasPrefix(r, "Bash(") && strings.HasSuffix(r, ")") && !strings.HasSuffix(r, "*)") {
		return []string{r, strings.TrimSuffix(r, ")") + " *)"}
	}
	return []string{r}
}

// nodeVersionOK reports node --version output at least 24.15, which
// context-mode 2.2 needs; below it only ctx_doctor comes up.
func nodeVersionOK(out string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimSpace(out), "v%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 24 || (major == 24 && minor >= 15)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func readTask(c delegarCmd, in io.Reader) (string, error) {
	task := c.task
	switch {
	case c.file != "":
		b, err := os.ReadFile(c.file)
		if err != nil {
			return "", err
		}
		task = string(b)
	case c.stdin:
		b, err := io.ReadAll(in)
		if err != nil {
			return "", err
		}
		task = string(b)
	}
	if strings.TrimSpace(task) == "" {
		return "", errors.New("tarefa vazia")
	}
	return task, nil
}

func cmLabel(how string, st claudejson.CMState) string {
	switch st {
	case claudejson.CMPresent:
		if how == "plugin" {
			return "plugin (todas as contas)"
		}
		return "MCP"
	case claudejson.CMAbsent:
		return "ausente"
	}
	return "desconhecido"
}

func (a *app) delegar(args []string) (int, error) {
	c, err := parseDelegar(args)
	if err != nil {
		return 2, err
	}
	store := runs.Store{Dir: a.p.RunsDir()}
	switch c.action {
	case "stats":
		fmt.Fprint(a.out, delegate.StatsSummary(delegate.ReadStats(a.p.StatsPath())))
		return 0, nil
	case "list":
		return a.delegarList(store)
	case "aguardar":
		m, err := store.Wait(c.id, nil, time.Second)
		if err != nil {
			return 1, err
		}
		return a.deliver(store, m), nil
	case "relatorio":
		m, err := store.Load(c.id)
		if err != nil {
			return 1, err
		}
		if !store.Ready(m) {
			fmt.Fprintf(a.errw, "csm: delegação %s ainda rodando (csm delegar --aguardar %s).\n", m.ID, m.ID)
			return 5, nil
		}
		return a.deliver(store, m), nil
	case "cancelar":
		if err := store.Cancel(c.id); err != nil {
			return 1, err
		}
		fmt.Fprintf(a.out, "delegação %s cancelada.\n", c.id)
		return 0, nil
	case "executar":
		return a.delegarExec(store, c.id), nil
	}
	return a.delegarStart(store, c)
}

// deliver prints a finished run's report and marks it delivered.
func (a *app) deliver(store runs.Store, m runs.Meta) int {
	text, code := store.Result(m)
	fmt.Fprint(a.out, text)
	if m.State == runs.Done || (m.State == runs.Running && !store.Live(m.ID)) {
		_ = store.Update(m.ID, func(x *runs.Meta) { x.State = runs.Delivered })
	}
	return code
}

// delegarStart checks what must fail fast, then hands the work to a detached
// runner and waits for its report (the runner goes on if this process dies).
func (a *app) delegarStart(store runs.Store, c delegarCmd) (int, error) {
	// An allow rule for csm delegar in a Claude that asks for permission must
	// not become a way around it.
	if bad := escalation(c.opts, findCaller(os.Getppid()), a.reg.AllowUnsafeDelegation); len(bad) > 0 {
		return 2, fmt.Errorf("recusado (%s): daria ao executor mais permissão do que esta sessão do Claude tem, "+
			"pois ela pede sua aprovação para comandos. Use regras específicas (ex.: --permitir \"Bash(go test *)\"), "+
			"abra o Claude com csm run --dsp ou ponha \"allowUnsafeDelegation\": true em %s",
			strings.Join(bad, ", "), a.p.Registry())
	}
	task, err := readTask(c, a.in)
	if err != nil {
		return 2, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return 1, err
	}
	origin := os.Getenv("CSM_PROFILE")
	if origin == "" {
		origin = a.reg.Primary
	}
	if !a.reg.Has(origin) {
		return 1, fmt.Errorf("conta de origem %q não existe", origin)
	}
	if c.opts.Account != "" && !a.reg.Has(c.opts.Account) {
		return 2, fmt.Errorf("perfil %q não existe", c.opts.Account)
	}
	if _, err := exec.LookPath("claude"); err != nil {
		return 2, errors.New("claude não encontrado no PATH")
	}
	required := a.reg.ContextModeRequired() && !c.noCM
	_, st := claudejson.ContextMode(a.p.PrimaryDir(), a.p.ConfigJSON(origin, a.reg.IsPrimary(origin)), cwd)
	switch {
	case st == claudejson.CMAbsent && required:
		fmt.Fprintf(a.errw, "csm: o delegar precisa do context-mode (economiza tokens nos executores). Instale no Claude:\n%s\nPara rodar sem: --sem-context-mode.\n", installLines("  "))
		return 4, nil
	case st == claudejson.CMUnknown:
		fmt.Fprintln(a.errw, "csm: aviso: não consegui ler a configuração de plugins/MCP; seguindo sem checar o context-mode.")
	}
	c.opts.ContextMode = st == claudejson.CMPresent
	if c.opts.ContextMode {
		if out, _ := exec.Command("node", "--version").Output(); !nodeVersionOK(string(out)) {
			fmt.Fprintf(a.errw, "csm: aviso: node %s é antigo para o context-mode (precisa 24.15+); sem ele os executores gastam mais. Veja csm doctor.\n", strings.TrimSpace(string(out)))
		}
	}
	if required {
		for _, n := range a.reg.All() {
			if _, s := claudejson.ContextMode(a.p.PrimaryDir(), a.p.ConfigJSON(n, a.reg.IsPrimary(n)), cwd); s == claudejson.CMAbsent {
				c.opts.Skip = append(c.opts.Skip, n)
			}
		}
	}
	now := time.Now()
	store.Cleanup(now, 7*24*time.Hour)
	id := session.NewID()[:8]
	// The run counts as live while someone holds its lock: this process until
	// the runner starts, then the runner (it gets the lock as LockFD).
	lock, err := store.Hold(id)
	if err != nil {
		return 1, err
	}
	defer lock.Close()
	m := runs.Meta{ID: id, Origin: origin, Session: os.Getenv("CSM_SESSION"), Cwd: cwd, Paths: c.opts.Paths, StartedAt: now, State: runs.Running}
	if err := store.Create(m); err != nil {
		return 1, err
	}
	ob, err := json.Marshal(c.opts)
	if err != nil {
		return 1, err
	}
	if err := runs.WriteFile(store.TaskPath(id), []byte(task)); err != nil {
		return 1, err
	}
	if err := runs.WriteFile(store.OptionsPath(id), ob); err != nil {
		return 1, err
	}
	exe, err := os.Executable()
	if err != nil {
		return 1, err
	}
	pid, exited, err := runs.Spawn(exe, []string{"delegar", "--executar", id}, os.Environ(), cwd, store.LogPath(id), lock)
	if err != nil {
		return 1, err
	}
	_ = lock.Close() // the runner holds it now
	_ = store.Update(id, func(x *runs.Meta) { x.PID = pid })
	fmt.Fprintf(a.errw, "csm: delegação %s iniciada (se esta janela fechar: csm delegar --aguardar %s).\n", id, id)
	m, err = store.Wait(id, exited, time.Second)
	if err != nil {
		return 1, err
	}
	return a.deliver(store, m), nil
}

// delegarExec is the detached runner: claim the folders, run, write the report.
func (a *app) delegarExec(store runs.Store, id string) int {
	// The run's lock came in as LockFD: keep it to this process, so a claude
	// (or anything it starts) that outlives the runner doesn't keep the run live.
	syscall.CloseOnExec(runs.LockFD)
	m, err := store.Load(id)
	if err != nil {
		fmt.Fprintln(a.errw, "csm:", err)
		return 1
	}
	finish := func(rep delegate.Report) int {
		_ = runs.WriteFile(store.ReportPath(id), []byte(rep.String()))
		_ = store.Update(id, func(x *runs.Meta) {
			if x.State == runs.Running {
				x.State, x.ExitCode = runs.Done, rep.ExitCode
			}
		})
		_ = os.Remove(store.TaskPath(id))
		return rep.ExitCode
	}
	task, err := os.ReadFile(store.TaskPath(id))
	var opts delegate.Options
	if err == nil {
		var ob []byte
		if ob, err = os.ReadFile(store.OptionsPath(id)); err == nil {
			err = json.Unmarshal(ob, &opts)
		}
	}
	if err != nil {
		return finish(delegate.Failure(err))
	}
	claims := delegate.ClaimsFor(a.p.DelegarDir(), m.Cwd, store.Live)
	release, err := claims.Take(id, opts.Paths, func(p string) {
		fmt.Fprintf(a.errw, "csm: esperando outra delegação liberar %s...\n", p)
	})
	if err != nil {
		return finish(delegate.Failure(err))
	}
	defer release()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		<-sig
		release()
		_ = store.Update(id, func(x *runs.Meta) { x.State = runs.Cancelled })
		_ = os.Remove(store.TaskPath(id))
		os.Exit(143)
	}()
	bin, err := exec.LookPath("claude")
	if err != nil {
		return finish(delegate.Failure(err))
	}
	rn := a.runner()
	rn.Cwd, rn.StaleAfter, rn.Out = m.Cwd, 15*time.Minute, a.errw
	rn.RefreshStale()
	rep := delegate.Run(delegate.Deps{R: rn, Bin: bin, Log: a.errw, Stats: a.p.StatsPath(), TaskID: id,
		Others: func() []string { return claims.Others(id) }}, m.Origin, string(task), opts)
	return finish(rep)
}

func (a *app) delegarList(store runs.Store) (int, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return 1, err
	}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tESTADO\tPASTAS\tINÍCIO")
	now := time.Now()
	for _, m := range store.List() {
		if m.Cwd != cwd {
			continue
		}
		state := m.State
		if state == runs.Running && store.Ready(m) {
			state = "parou"
		}
		p := strings.Join(m.Paths, ",")
		if p == "" {
			p = "."
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", m.ID, state, p, ago(m.StartedAt, now))
	}
	return 0, tw.Flush()
}
