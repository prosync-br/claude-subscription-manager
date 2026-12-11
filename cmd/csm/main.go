package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"claude-subscription-manager/internal/claudejson"
	"claude-subscription-manager/internal/credentials"
	"claude-subscription-manager/internal/notify"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/profile"
	"claude-subscription-manager/internal/registry"
	"claude-subscription-manager/internal/runner"
	"claude-subscription-manager/internal/usage"
)

var version = "dev"

const usageText = `csm — várias assinaturas do Claude Code na mesma máquina

Uso:
  csm add <nome> [--sem-rodizio]  cria um perfil e abre o Claude para /login
  csm remove <nome> [--yes]   remove um perfil (pasta e login dele)
  csm list                    lista os perfis
  csm status [--refresh]      uso de cada conta (5h / 7 dias)
  csm refresh [nome...]       atualiza o uso (roda /usage sozinho, não gasta limite)
  csm use <nome> [args]       abre o Claude nessa conta (com rodízio ou não)
  csm run [--balancear|--rodizio] [args]
                              abre na conta escolhida pelo modo e, ao bater o
                              limite, continua sozinho na próxima
  csm modo [rodizio|balancear] mostra ou muda como o csm escolhe a conta
  csm delegar "<tarefa>" [--pastas a,b] ...
                              roda a tarefa noutra conta e valida em outra
                              (csm delegar --lista | --aguardar | --stats)
  csm rodizio <nome> [on|off] mostra ou muda se a conta entra no rodízio
  csm trocar [nome]           de dentro do Claude: continua esta conversa noutra
                              conta (sem nome: a melhor pelo modo). Também /trocar

  args vão para o Claude (ex.: --continue, --model opus).
  --dsp = --dangerously-skip-permissions
  csm sync                    recria links e copia mcpServers do principal
  csm doctor                  verifica a instalação
  csm version
`

type app struct {
	p    paths.Paths
	reg  registry.Registry
	mgr  profile.Manager
	in   *bufio.Reader
	out  io.Writer
	errw io.Writer
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	p, err := paths.FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, "csm:", err)
		return 1
	}
	reg, err := registry.Load(p.Registry())
	if err != nil {
		fmt.Fprintln(os.Stderr, "csm:", err)
		return 1
	}
	a := &app{p: p, reg: reg, mgr: profile.Manager{P: p, Creds: credentials.ForOS()},
		in: bufio.NewReader(os.Stdin), out: os.Stdout, errw: os.Stderr}
	if len(args) == 0 {
		fmt.Fprint(a.out, usageText)
		return 0
	}
	var code int
	switch cmd, rest := args[0], args[1:]; cmd {
	case "add":
		code, err = a.add(rest)
	case "remove", "rm":
		code, err = a.remove(rest)
	case "list", "ls":
		code, err = a.list()
	case "status":
		code, err = a.status(rest)
	case "refresh":
		code, err = a.refresh(rest)
	case "use":
		code, err = a.use(rest)
	case "run":
		code, err = a.runAuto(rest)
	case "rodizio":
		code, err = a.rotation(rest)
	case "trocar":
		code, err = a.trocar(rest)
	case "modo":
		code, err = a.mode(rest)
	case "delegar":
		code, err = a.delegar(rest)
	case "sync":
		code, err = a.sync()
	case "doctor":
		code, err = a.doctor()
	case "version", "--version", "-v":
		fmt.Fprintln(a.out, version)
	case "help", "--help", "-h":
		fmt.Fprint(a.out, usageText)
	default:
		fmt.Fprintf(a.errw, "csm: comando desconhecido %q\n\n%s", cmd, usageText)
		return 2
	}
	if err != nil {
		fmt.Fprintln(a.errw, "csm:", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

func (a *app) ask(q string, defYes bool) bool {
	fmt.Fprint(a.out, q)
	line, _ := a.in.ReadString('\n')
	s := strings.ToLower(strings.TrimSpace(line))
	if s == "" {
		return defYes
	}
	return s == "s" || s == "sim" || s == "y" || s == "yes"
}

func (a *app) loggedIn(name string) bool {
	prim := a.reg.IsPrimary(name)
	return a.mgr.Creds.LoggedIn(a.p.ConfigDir(name, prim), prim)
}

func (a *app) runner() runner.Runner {
	rn := runner.Runner{P: a.p, Reg: a.reg, ClaudeBin: "claude", Notify: notify.Desktop,
		Prompt: func(q string) bool { return a.ask(q, true) }, Now: time.Now, Out: a.errw,
		LoggedIn: a.loggedIn}
	rn.Refresh = rn.RefreshProfile
	return rn
}

// refresh updates usage for the named profiles (all logged-in ones if empty).
func (a *app) refresh(names []string) (int, error) {
	if len(names) == 0 {
		names = a.reg.All()
	}
	var todo []string
	for _, n := range names {
		switch {
		case !a.reg.Has(n):
			return 1, fmt.Errorf("perfil %q não existe", n)
		case !a.loggedIn(n):
			fmt.Fprintf(a.out, "%s: sem login, pulando (rode csm use %s e faça /login)\n", n, n)
		default:
			todo = append(todo, n)
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	fmt.Fprintf(a.out, "Atualizando uso de %s (uns 5s, não gasta limite)...\n", strings.Join(todo, ", "))
	failed := 0
	results := a.runner().RefreshAll(todo)
	for _, n := range todo {
		if err := results[n]; err != nil {
			failed++
			fmt.Fprintf(a.out, "%s: falhou (%v)\n", n, err)
		} else {
			fmt.Fprintf(a.out, "%s: ok\n", n)
		}
	}
	if failed > 0 {
		return 1, nil
	}
	return 0, nil
}

// claudeArgs turns csm run/use arguments into Claude Code arguments:
// "--dsp" is short for --dangerously-skip-permissions, a bare "--" is
// dropped, and everything else passes through unchanged.
func claudeArgs(args []string) []string {
	var out []string
	for _, a := range args {
		switch a {
		case "--":
		case "--dsp":
			out = append(out, "--dangerously-skip-permissions")
		default:
			out = append(out, a)
		}
	}
	return out
}

// parseAddArgs reads csm add's arguments: one name and optional --sem-rodizio.
func parseAddArgs(args []string) (name string, rotation, ok bool) {
	rotation = true
	for _, x := range args {
		switch {
		case x == "--sem-rodizio":
			rotation = false
		case strings.HasPrefix(x, "-") || name != "":
			return "", false, false
		default:
			name = x
		}
	}
	return name, rotation, name != ""
}

func (a *app) add(args []string) (int, error) {
	name, rotation, ok := parseAddArgs(args)
	if !ok {
		return 2, errors.New("uso: csm add <nome> [--sem-rodizio]")
	}
	if err := a.reg.Add(name); err != nil {
		return 1, err
	}
	if err := a.reg.SetRotation(name, rotation); err != nil {
		return 1, err
	}
	if err := a.mgr.Create(name, a.reg.ExtraShared); err != nil {
		return 1, err
	}
	if err := registry.Save(a.p.Registry(), a.reg); err != nil {
		return 1, err
	}
	fmt.Fprintf(a.out, "Perfil %q criado em %s\n", name, a.p.ProfileDir(name))
	if !a.ask("Abrir o Claude agora para fazer /login? [S/n] ", true) {
		fmt.Fprintf(a.out, "Depois rode: csm use %s  (e faça /login)\n", name)
		return 0, nil
	}
	fmt.Fprintln(a.out, "Dentro do Claude: digite /login, entre com a conta e depois /exit.")
	return a.runner().Launch(name, nil)
}

func (a *app) remove(args []string) (int, error) {
	yes := false
	var names []string
	for _, x := range args {
		if x == "--yes" || x == "-y" {
			yes = true
		} else {
			names = append(names, x)
		}
	}
	if len(names) != 1 {
		return 2, errors.New("uso: csm remove <nome> [--yes]")
	}
	name := names[0]
	if a.reg.IsPrimary(name) {
		return 1, fmt.Errorf("o perfil principal %q não pode ser removido", name)
	}
	if !a.reg.Has(name) {
		return 1, fmt.Errorf("perfil %q não existe", name)
	}
	if !yes && !a.ask(fmt.Sprintf("Remover o perfil %q e o login dele? Configs e sessões compartilhadas NÃO são apagadas. [s/N] ", name), false) {
		fmt.Fprintln(a.out, "Cancelado.")
		return 0, nil
	}
	if err := a.mgr.Delete(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 1, err
	}
	_ = a.reg.Remove(name)
	if err := registry.Save(a.p.Registry(), a.reg); err != nil {
		return 1, err
	}
	fmt.Fprintf(a.out, "Perfil %q removido.\n", name)
	return 0, nil
}

func (a *app) list() (int, error) {
	for _, n := range a.reg.All() {
		var tags []string
		if a.reg.IsPrimary(n) {
			tags = append(tags, "principal")
		}
		if !a.reg.Rotates(n) {
			tags = append(tags, "sem rodízio")
		}
		if len(tags) > 0 {
			fmt.Fprintf(a.out, "%s (%s)\n", n, strings.Join(tags, ", "))
		} else {
			fmt.Fprintln(a.out, n)
		}
	}
	return 0, nil
}

// rotation shows or changes whether csm may pick an account on its own.
// trocar asks the csm run that opened this Claude to continue the
// conversation on another account. It only works inside that Claude, which
// gets the request file as CSM_SWITCH.
func (a *app) trocar(args []string) (int, error) {
	if len(args) > 1 {
		return 2, errors.New("uso: csm trocar [nome]")
	}
	file, current := os.Getenv("CSM_SWITCH"), os.Getenv("CSM_PROFILE")
	if file == "" || current == "" {
		return 1, errors.New("este Claude não foi aberto pelo csm; saia e rode csm use <nome>")
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	target, same, err := a.runner().SwitchTarget(current, name)
	if err != nil {
		return 1, err
	}
	if same {
		fmt.Fprintf(a.out, "csm: já está em %s.\n", target)
		return 0, nil
	}
	if err := runner.RequestSwitch(file, target); err != nil {
		return 1, fmt.Errorf("não consegui pedir a troca (%v); o csm run ainda está aberto?", err)
	}
	fmt.Fprintf(a.out, "csm: trocando de %s para %s...\n", current, target)
	return 0, nil
}

func (a *app) rotation(args []string) (int, error) {
	const help = "uso: csm rodizio <nome> [on|off]"
	if len(args) == 0 || len(args) > 2 {
		return 2, errors.New(help)
	}
	name := args[0]
	if !a.reg.Has(name) {
		return 1, fmt.Errorf("perfil %q não existe", name)
	}
	if len(args) == 2 {
		if args[1] != "on" && args[1] != "off" {
			return 2, errors.New(help)
		}
		if err := a.reg.SetRotation(name, args[1] == "on"); err != nil {
			return 1, err
		}
		if err := registry.Save(a.p.Registry(), a.reg); err != nil {
			return 1, err
		}
	}
	state := "on"
	if !a.reg.Rotates(name) {
		state = "off"
	}
	fmt.Fprintf(a.out, "%s: rodízio %s\n", name, state)
	return 0, nil
}

type statusRow struct {
	Name       string
	LoggedIn   bool
	NoRotation bool
	Usage      usage.Usage
	SameAs     []string // other profiles logged in to the same account
}

func (a *app) status(args []string) (int, error) {
	for _, x := range args {
		if x != "--refresh" && x != "-r" {
			return 2, errors.New("uso: csm status [--refresh]")
		}
		if _, err := a.refresh(nil); err != nil {
			return 1, err
		}
		fmt.Fprintln(a.out)
	}
	var rows []statusRow
	for _, n := range a.reg.All() {
		prim := a.reg.IsPrimary(n)
		rows = append(rows, statusRow{
			Name:       n,
			LoggedIn:   a.mgr.Creds.LoggedIn(a.p.ConfigDir(n, prim), prim),
			NoRotation: !a.reg.Rotates(n),
			Usage:      usage.Read(a.p.ConfigJSON(n, prim)),
		})
	}
	markShared(rows)
	now := time.Now()
	writeStatus(a.out, rows, now, a.reg.WarnThreshold, useColor(a.out))
	fmt.Fprintln(a.out)
	fmt.Fprintln(a.out, modeLine(a.reg, a.runner().Pool(""), now))
	return 0, nil
}

// joinPT joins names as "a, b e c".
func joinPT(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " e " + names[len(names)-1]
}

// markShared fills SameAs for profiles logged in to the same account.
func markShared(rows []statusRow) {
	for i := range rows {
		for j := range rows {
			if i != j && rows[i].Usage.Account != "" && rows[i].Usage.Account == rows[j].Usage.Account {
				rows[i].SameAs = append(rows[i].SameAs, rows[j].Name)
			}
		}
	}
}

// useColor: ANSI styling only on a terminal, and never with NO_COLOR set.
func useColor(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func writeStatus(w io.Writer, rows []statusRow, now time.Time, threshold float64, color bool) {
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PERFIL\tLOGIN\tRODÍZIO\t5H\tRESET 5H\t7D\tRESET 7D\tATUALIZADO")
	for _, r := range rows {
		login := "não"
		if r.LoggedIn {
			login = "sim"
		}
		rotation := "sim"
		if r.NoRotation || r.Usage.Inactive {
			rotation = "não"
		}
		if !r.Usage.Known {
			fmt.Fprintf(tw, "%s\t%s\t%s\t?\t-\t?\t-\tsem dados\n", r.Name, login, rotation)
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, login, rotation,
			pct(r.Usage.FiveHour, now, threshold), when(r.Usage.FiveHour.ResetsAt, now),
			pct(r.Usage.SevenDay, now, threshold), when(r.Usage.SevenDay.ResetsAt, now),
			ago(r.Usage.FetchedAt, now))
	}
	tw.Flush()
	// Strike through unpaid accounts. Styling goes on after tabwriter has
	// aligned the columns, so the escape codes do not count as width.
	lines := strings.SplitAfter(table.String(), "\n")
	for i, l := range lines {
		if i > 0 && i <= len(rows) && rows[i-1].Usage.Inactive && color {
			l = "\x1b[9;2m" + strings.TrimSuffix(l, "\n") + "\x1b[0m\n"
		}
		io.WriteString(w, l)
	}
	var notes, said []string
	for _, r := range rows {
		if r.Usage.Inactive {
			notes = append(notes, fmt.Sprintf("%s: assinatura inativa (o Claude não vê plano pago nesta conta). Fica fora do rodízio até voltar.", r.Name))
		}
		if len(r.SameAs) > 0 && !slices.Contains(said, r.Name) {
			group := append([]string{r.Name}, r.SameAs...)
			said = append(said, group...)
			notes = append(notes, fmt.Sprintf("%s estão logados na mesma conta (um limite só). No perfil errado: csm use <perfil>, /logout e /login com a conta certa.", joinPT(group)))
		}
	}
	if len(notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range notes {
			fmt.Fprintln(w, "! "+n)
		}
	}
}

func pct(w usage.Window, now time.Time, threshold float64) string {
	v := w.At(now)
	s := fmt.Sprintf("%.0f%%", v)
	if v >= threshold {
		s += " !"
	}
	return s
}

func when(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	if now.After(t) {
		return "resetado"
	}
	return t.Local().Format("02/01 15:04")
}

func ago(t, now time.Time) string {
	if t.IsZero() || t.Unix() <= 0 {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "agora"
	case d < time.Hour:
		return fmt.Sprintf("há %dmin", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("há %dh", int(d.Hours()))
	default:
		return fmt.Sprintf("há %dd", int(d.Hours()/24))
	}
}

func (a *app) use(args []string) (int, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return 2, errors.New("uso: csm use <nome> [--dsp] [args do claude]")
	}
	return a.runner().Use(args[0], claudeArgs(args[1:]))
}

func (a *app) runAuto(args []string) (int, error) {
	mode, rest := runMode(args)
	rn := a.runner()
	rn.Mode = mode
	return rn.Auto(claudeArgs(rest))
}

// runMode takes csm run's own --balancear/--rodizio out of the Claude args.
func runMode(args []string) (mode string, rest []string) {
	for _, x := range args {
		switch x {
		case "--balancear":
			mode = registry.ModeBalance
		case "--rodizio":
			mode = registry.ModeRotation
		default:
			rest = append(rest, x)
		}
	}
	return mode, rest
}

// mode shows or sets how csm picks accounts by default.
func (a *app) mode(args []string) (int, error) {
	const help = "uso: csm modo [rodizio|balancear]"
	switch len(args) {
	case 0:
	case 1:
		if registry.ValidMode(args[0]) != nil {
			return 2, errors.New(help)
		}
		a.reg.Mode = args[0]
		if err := registry.Save(a.p.Registry(), a.reg); err != nil {
			return 1, err
		}
	default:
		return 2, errors.New(help)
	}
	fmt.Fprintf(a.out, "modo: %s\n", a.reg.ModeOrDefault())
	return 0, nil
}

// modeLine names the mode and the order csm would open accounts in now.
func modeLine(reg registry.Registry, cands []usage.Candidate, now time.Time) string {
	var order []usage.Candidate
	if reg.ModeOrDefault() == registry.ModeBalance {
		order = usage.Balance(cands, nil, reg.WarnThreshold, now)
	} else {
		for _, c := range usage.Rank(cands, now) {
			if c.Usage.Known && c.Usage.Effective(now) < reg.WarnThreshold {
				order = append(order, c)
			}
		}
	}
	names := []string{}
	for _, c := range order {
		names = append(names, c.Name)
	}
	if len(names) == 0 {
		names = []string{"nenhuma conta disponível"}
	}
	return fmt.Sprintf("Modo: %s. Ordem agora: %s", reg.ModeOrDefault(), strings.Join(names, ", "))
}

func (a *app) sync() (int, error) {
	fmt.Fprintln(a.out, "Dica: feche sessões abertas dos perfis antes do sync.")
	for _, n := range a.reg.Profiles {
		res, err := a.mgr.Link(n, a.reg.ExtraShared)
		if err != nil {
			return 1, fmt.Errorf("%s: %w", n, err)
		}
		if err := claudejson.SyncMCP(a.p.PrimaryJSON(), a.p.ProfileJSON(n)); err != nil {
			return 1, fmt.Errorf("%s: %w", n, err)
		}
		fmt.Fprintf(a.out, "%s: %d link(s) criado(s), mcpServers sincronizados", n, len(res.Created))
		if len(res.Conflicts) > 0 {
			fmt.Fprintf(a.out, "; conflito (arquivo real no lugar do link): %s", strings.Join(res.Conflicts, ", "))
		}
		fmt.Fprintln(a.out)
	}
	return 0, nil
}

func (a *app) doctor() (int, error) {
	problems := 0
	report := func(ok bool, msg string) {
		mark := " ok "
		if !ok {
			mark = "ERRO"
			problems++
		}
		fmt.Fprintf(a.out, "[%s] %s\n", mark, msg)
	}
	bin, err := exec.LookPath("claude")
	report(err == nil, "claude no PATH "+bin)
	if err == nil {
		if v, err := exec.Command(bin, "--version").Output(); err == nil {
			fmt.Fprintf(a.out, "       versão: %s", v)
		}
	}
	_, err = os.Stat(a.p.PrimaryDir())
	report(err == nil, "config principal "+a.p.PrimaryDir())
	for _, n := range a.reg.All() {
		prim := a.reg.IsPrimary(n)
		report(a.mgr.Creds.LoggedIn(a.p.ConfigDir(n, prim), prim), n+": login salvo")
		report(usage.Read(a.p.ConfigJSON(n, prim)).Known, n+": dados de uso legíveis (use o perfil uma vez se faltar)")
		if !prim {
			b := a.mgr.Broken(n, a.reg.ExtraShared)
			msg := n + ": links compartilhados"
			if len(b) > 0 {
				msg += " quebrados: " + strings.Join(b, ", ") + " (rode csm sync)"
			}
			report(len(b) == 0, msg)
		}
	}
	cwd, _ := os.Getwd()
	missing := false
	for _, n := range a.reg.All() {
		how, st := claudejson.ContextMode(a.p.PrimaryDir(), a.p.ConfigJSON(n, a.reg.IsPrimary(n)), cwd)
		report(st != claudejson.CMAbsent, n+": context-mode "+cmLabel(how, st))
		missing = missing || st == claudejson.CMAbsent
	}
	if !missing {
		out, _ := exec.Command("node", "--version").Output()
		report(nodeVersionOK(string(out)), "node "+strings.TrimSpace(string(out))+" para o context-mode (precisa 24.15 ou mais novo; abaixo disso ele só sobe o ctx_doctor)")
	}
	if missing {
		fmt.Fprintf(a.out, "       o csm delegar precisa do context-mode. Instale uma vez na conta principal (vale para todas):\n%s\n       Instalou como MCP? Rode csm sync para copiar para as outras contas.\n", installLines("         "))
	}
	if problems > 0 {
		return 1, nil
	}
	return 0, nil
}
