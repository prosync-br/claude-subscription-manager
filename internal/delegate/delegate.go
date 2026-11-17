package delegate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"claude-subscription-manager/internal/runner"
	"claude-subscription-manager/internal/session"
	"claude-subscription-manager/internal/usage"
)

// Options is what the user asked for (saved as opcoes.json by the CLI).
type Options struct {
	Paths          []string `json:"paths,omitempty"`
	Account        string   `json:"account,omitempty"`
	Rounds         int      `json:"rounds"`
	Model          string   `json:"model,omitempty"`
	ValidatorModel string   `json:"validatorModel,omitempty"`
	DSP            bool     `json:"dsp,omitempty"`
	NoValidate     bool     `json:"noValidate,omitempty"`
	ContextMode    bool     `json:"contextMode"`
	Skip           []string `json:"skip,omitempty"`  // accounts without context-mode
	Allow          []string `json:"allow,omitempty"` // extra allowed tools (test/build commands)
}

// Deps is what Run needs from the outside.
type Deps struct {
	R      runner.Runner   // Cwd is the project folder
	Bin    string          // claude binary
	Log    io.Writer       // progress lines (the run's log)
	Stats  string          // stats.jsonl ("" turns stats off)
	TaskID string          // run id, groups stats per delegation
	Others func() []string // paths other live delegations claim (nil → none)
}

const (
	Approved    = "APROVADO"
	DoneNoCheck = "FEITO (sem validação)"
	Rejected    = "REPROVADO"
	Failed      = "ERRO"
)

// Report is what the orchestrator reads: short on purpose.
type Report struct {
	Status    string
	Worker    string
	Validator string
	Rounds    int
	Summary   string
	DiffStat  string
	Problems  []Problem
	Doubts    []string
	Notes     []string
	Err       string
	ExitCode  int
}

// Failure is the report of a run that could not start.
func Failure(err error) Report { return Report{Status: Failed, Err: err.Error(), ExitCode: 1} }

func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "csm delegar: %s\n", r.Status)
	if r.Worker != "" {
		v := r.Validator
		if v == "" {
			v = "-"
		}
		fmt.Fprintf(&b, "executor: %s  validador: %s  rodadas: %d\n", r.Worker, v, r.Rounds)
	}
	if r.Summary != "" {
		fmt.Fprintf(&b, "resumo: %s\n", r.Summary)
	}
	if r.DiffStat != "" {
		fmt.Fprintf(&b, "arquivos:\n%s\n", r.DiffStat)
	}
	if len(r.Problems) > 0 {
		b.WriteString("problemas:\n")
		for _, p := range r.Problems {
			kind := "menor"
			if p.Blocking {
				kind = "bloqueante"
			}
			fmt.Fprintf(&b, "- [%s] %s: %s\n", kind, p.Where, p.What)
		}
	}
	if len(r.Doubts) > 0 {
		b.WriteString("dúvidas do executor:\n")
		for _, d := range r.Doubts {
			fmt.Fprintf(&b, "- %s\n", d)
		}
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "nota: %s\n", n)
	}
	if r.Err != "" {
		fmt.Fprintf(&b, "erro: %s\n", r.Err)
	}
	return b.String()
}

var errNoAccount = errors.New("nenhuma conta disponível")

// limitContinue resumes the worker on the next account after a limit.
const limitContinue = "continue"

type job struct {
	d       Deps
	o       Options
	origin  string
	c       caller
	cands   []usage.Candidate
	limited []string // accounts that hit the limit in this delegation
	rep     Report
}

// Run carries out one delegation: the worker on the most urgent account,
// its changes measured against a snapshot, the validator on another account,
// and up to o.Rounds fixes on the worker's own account (its cache is warm).
func Run(d Deps, origin, task string, o Options) Report {
	j := &job{d: d, o: o, origin: origin,
		c: caller{Bin: d.Bin, Dir: d.R.Cwd, MarkerDir: d.R.P.LimitDir(), Env: d.R.Env}}
	if err := j.setup(); err != nil {
		return j.fail(err)
	}
	git := IsRepo(d.R.Cwd)
	var before string
	if git {
		var err error
		if before, err = Tree(d.R.Cwd); err != nil {
			git = false
			j.note("sem diff: " + err.Error())
		}
	} else {
		j.note("pasta sem git: sem diff; o validador inspecionou os arquivos.")
	}
	sid := session.NewID()
	worker, w, err := j.work("", sid, workerPrompt(task, o.Paths), false, 0)
	if err != nil {
		return j.fail(err)
	}
	var reopened []Problem
	for round := 0; ; round++ {
		j.rep.Worker, j.rep.Rounds, j.rep.Summary, j.rep.Doubts = worker, round+1, w.Summary, w.Doubts
		ch := j.changes(git, before)
		j.rep.DiffStat = ch.stat
		problems := ch.outside
		if !o.NoValidate {
			prompt := validatorPrompt(task, w.Summary, ch.diff, ch.trees, git)
			if round > 0 {
				prompt = revalidatePrompt(reopened, ch.diff, ch.trees, git)
			}
			v, err := j.validate(worker, prompt, round)
			if err != nil {
				return j.fail(err)
			}
			if edits := j.validatorEdits(git, ch.trees[1]); len(edits) > 0 {
				j.rep.Problems = append(problems, edits...)
				j.note("o validador mudou arquivos; confira antes de usar o resultado.")
				j.rep.Status, j.rep.ExitCode = Rejected, 1
				return j.rep
			}
			problems = append(problems, v.Problems...)
			if !v.Approved && len(blocking(problems)) == 0 {
				// Nothing to hand back to the worker: stop instead of spending rounds.
				j.rep.Problems = problems
				j.note("o validador reprovou sem apontar problema bloqueante; confira os problemas acima.")
				j.rep.Status, j.rep.ExitCode = Rejected, 1
				return j.rep
			}
		}
		j.rep.Problems = problems
		reopened = blocking(problems)
		switch {
		case len(reopened) == 0 && o.NoValidate:
			j.rep.Status = DoneNoCheck
			return j.rep
		case len(reopened) == 0:
			j.rep.Status = Approved
			return j.rep
		case round >= o.Rounds:
			j.rep.Status, j.rep.ExitCode = Rejected, 1
			return j.rep
		}
		fmt.Fprintf(d.Log, "csm: reprovado; rodada %d no executor %s.\n", round+2, worker)
		if worker, w, err = j.work(worker, sid, fixPrompt(reopened), true, round+1); err != nil {
			return j.fail(err)
		}
	}
}

// setup decides which accounts this delegation may use.
func (j *job) setup() error {
	r := j.d.R
	if !r.Reg.Has(j.origin) {
		return fmt.Errorf("conta de origem %q não existe", j.origin)
	}
	only := func(c []usage.Candidate, name string) []usage.Candidate {
		return slices.DeleteFunc(c, func(x usage.Candidate) bool { return x.Name != name })
	}
	pool := r.Pool(j.origin)
	switch {
	case !r.Reg.Rotates(j.origin):
		if j.o.Account != "" && j.o.Account != j.origin {
			return fmt.Errorf("a conta %s não tem rodízio: a tarefa só pode rodar nela", j.origin)
		}
		pool = only(pool, j.origin)
		j.note(fmt.Sprintf("conta %s sem rodízio: a tarefa rodou só nela.", j.origin))
	case j.o.Account != "":
		if !r.Reg.Has(j.o.Account) {
			return fmt.Errorf("perfil %q não existe", j.o.Account)
		}
		pool = only(r.Candidates(), j.o.Account)
	}
	var skipped []string
	pool = slices.DeleteFunc(pool, func(c usage.Candidate) bool {
		if slices.Contains(j.o.Skip, c.Name) {
			skipped = append(skipped, c.Name)
			return true
		}
		return false
	})
	if len(skipped) > 0 {
		j.note("sem context-mode, fora desta delegação: " + strings.Join(skipped, ", ") + " (rode csm sync)")
	}
	j.cands = pool
	return nil
}

func (j *job) note(s string) { j.rep.Notes = append(j.rep.Notes, s) }

func (j *job) fail(err error) Report {
	j.rep.Status, j.rep.Err, j.rep.ExitCode = Failed, err.Error(), 1
	if errors.Is(err, errNoAccount) {
		j.rep.ExitCode = 3
		j.rep.Err = err.Error() + "; " + j.d.R.NoAccountMsg(j.cands, j.d.R.Now())
	}
	return j.rep
}

// brake is the 5h ceiling for the worker: the configured brake when csm
// chooses, the warn threshold when only one account is allowed.
func (j *job) brake() float64 {
	if j.o.Account != "" || !j.d.R.Reg.Rotates(j.origin) {
		return j.d.R.Reg.WarnThreshold
	}
	return j.d.R.Reg.Brake()
}

// allowed is what the worker (or the validator) may run without asking.
func (j *job) allowed(worker bool) []string {
	out := append(slices.Clone(readTools), ctxRead...)
	if worker {
		out = append(out, ctxRun...)
	}
	return append(out, j.o.Allow...)
}

func (j *job) pick(maxPct float64, exclude ...string) (string, bool) {
	b := usage.Balance(j.cands, append(exclude, j.limited...), maxPct, j.d.R.Now())
	if len(b) == 0 {
		return "", false
	}
	return b[0].Name, true
}

// work runs the worker on account (picking one when ""), moving to the next
// account whenever it hits the limit. It returns the account that finished.
func (j *job) work(account, sid, prompt string, resume bool, round int) (string, workerOut, error) {
	for {
		if account == "" {
			var ok bool
			if account, ok = j.pick(j.brake()); !ok {
				return "", workerOut{}, errNoAccount
			}
			j.d.R.CarryTrust(j.origin, account)
		}
		flags := []string{"--permission-mode", "acceptEdits", "--json-schema", workerSchema}
		if resume {
			flags = append(flags, "--resume", sid)
		} else {
			flags = append(flags, "--session-id", sid)
		}
		if j.o.Model != "" {
			flags = append(flags, "--model", j.o.Model)
		}
		if j.o.DSP {
			flags = append(flags, "--dangerously-skip-permissions")
		}
		fmt.Fprintf(j.d.Log, "csm: executor em %s.\n", account)
		res, err := j.c.call(account, prompt, flags, j.allowed(true), gitRules)
		j.record(account, "executor", round, res)
		if err != nil {
			return account, workerOut{}, err
		}
		if res.Limited {
			fmt.Fprintf(j.d.Log, "csm: %s bateu o limite; o executor continua noutra conta.\n", account)
			j.limited = append(j.limited, account)
			account, resume, prompt = "", true, limitContinue
			continue
		}
		var w workerOut
		if err := json.Unmarshal(res.Data, &w); err != nil {
			return account, w, fmt.Errorf("o executor não respondeu no formato pedido: %s", res.Text)
		}
		return account, w, nil
	}
}

// validate runs the validator, preferably on an account other than the
// worker's, read-only, and moves on when it hits the limit.
func (j *job) validate(worker, prompt string, round int) (verdict, error) {
	for {
		v, ok := j.pick(j.d.R.Reg.WarnThreshold, worker)
		if !ok {
			if slices.Contains(j.limited, worker) {
				return verdict{}, errNoAccount
			}
			v = worker
		}
		j.d.R.CarryTrust(j.origin, v)
		flags := []string{"--json-schema", validatorSchema, "--no-session-persistence"}
		if j.o.ValidatorModel != "" {
			flags = append(flags, "--model", j.o.ValidatorModel)
		}
		// Never --dangerously-skip-permissions here: the validator only reads,
		// and runs tests only where the user's own allow rules let it.
		fmt.Fprintf(j.d.Log, "csm: validador em %s.\n", v)
		res, err := j.c.call(v, prompt, flags, j.allowed(false), append(slices.Clone(writeTools), gitRules...))
		j.record(v, "validador", round, res)
		if err != nil {
			return verdict{}, err
		}
		if res.Limited {
			j.limited = append(j.limited, v)
			continue
		}
		var out verdict
		if err := json.Unmarshal(res.Data, &out); err != nil {
			return out, fmt.Errorf("o validador não respondeu no formato pedido: %s", res.Text)
		}
		j.rep.Validator = v
		return out, nil
	}
}

type changeSet struct {
	diff, stat string
	trees      [2]string
	outside    []Problem
}

// changes compares the folder with the snapshot taken before the worker.
// With --pastas, a file changed outside them (and outside what other live
// delegations claim) is a blocking problem csm finds without a model.
func (j *job) changes(git bool, before string) changeSet {
	if !git {
		return changeSet{}
	}
	cwd := j.d.R.Cwd
	after, err := Tree(cwd)
	if err != nil {
		j.note("sem diff depois do executor: " + err.Error())
		return changeSet{}
	}
	cs := changeSet{trees: [2]string{before, after}}
	cs.diff, _ = Diff(cwd, before, after, j.o.Paths)
	cs.stat, _ = DiffStat(cwd, before, after, j.o.Paths)
	if len(j.o.Paths) == 0 {
		return cs
	}
	var others []string
	if j.d.Others != nil {
		others = j.d.Others()
	}
	names, _ := Changed(cwd, before, after)
	for _, n := range names {
		if !within(n, j.o.Paths) && (len(others) == 0 || !within(n, others)) {
			cs.outside = append(cs.outside, Problem{Blocking: true, Where: n, What: "mudou fora de --pastas (se foi o executor, desfaça)"})
		}
	}
	return cs
}

// validatorEdits lists files that changed during validation (within this
// delegation's paths, so other delegations' work doesn't count).
func (j *job) validatorEdits(git bool, before string) []Problem {
	if !git || before == "" {
		return nil
	}
	after, err := Tree(j.d.R.Cwd)
	if err != nil || after == before {
		return nil
	}
	names, _ := Changed(j.d.R.Cwd, before, after)
	var out []Problem
	for _, n := range names {
		if len(j.o.Paths) == 0 || within(n, j.o.Paths) {
			out = append(out, Problem{Blocking: true, Where: n, What: "alterado pelo validador (ele não deveria editar)"})
		}
	}
	return out
}

func (j *job) record(account, role string, round int, res callResult) {
	if j.d.Stats == "" {
		return
	}
	_ = AppendStat(j.d.Stats, Stat{At: j.d.R.Now(), Task: j.d.TaskID, Account: account, Role: role, Round: round,
		ContextMode: j.o.ContextMode, Seconds: res.Seconds, CostUSD: res.CostUSD, Usage: res.Usage})
}
