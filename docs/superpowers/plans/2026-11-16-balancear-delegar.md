# Modo balancear + `csm delegar` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Spread usage across accounts by urgency (modo balancear) and let the orchestrator conversation hand self-contained tasks to other accounts with a validator (`csm delegar`), surviving account switches.

**Architecture:** Phase A adds a pure urgency score (`usage.Balance`), a `mode` in `csm.json`, and wires it into `runner` and the CLI. Phase B adds `internal/runs` (on-disk state of detached runs), `internal/delegate` (claims, git snapshots, `claude -p` caller, prompts, stats, the worker/validator flow), runner hooks (env, orchestrator prompt, pending-runs line on resume) and the `csm delegar` CLI. Each delegation runs in a detached process (`Setsid`) so closing Claude never kills it.

**Tech Stack:** Go stdlib only (module `go 1.22`, toolchain via `./scripts/go`), `git` CLI for snapshots, Claude Code CLI (`claude -p --output-format json --json-schema`).

Spec: `docs/superpowers/specs/2026-11-16-balancear-delegar-design.md`
Branch: `feat/balancear-delegar` (already exists; commit there).

All test commands run from the repo root. `./scripts/go` is the Go binary.

## File map

```
Phase A
internal/usage/usage.go              + Score, Balance
internal/registry/registry.go        + Mode, BrakePct, RequireContextMode, helpers
internal/runner/runner.go            + Runner.Mode, pick(); Auto/pickNext use it
cmd/csm/main.go                      + csm modo, run --balancear/--rodizio, status mode line
README.md                            + "Modo balancear"

Phase B
internal/paths/paths.go              + DelegarDir, RunsDir, StatsPath
internal/claudejson/contextmode.go   new: ContextMode detection
internal/runs/runs.go                new: Meta/Store, Spawn, Wait, Result, Cancel, Alive
internal/fakeclaude/fakeclaude.go    new: shell stand-in for `claude -p` (tests only)
internal/runner/export.go            new: exports reused by delegate
internal/runner/orchestrator.go      new: orchestrator prompt, hasSystemPrompt, resumePrompt, warnRunning
internal/runner/runner.go            env CSM_PROFILE/CSM_SESSION, Session, launch/drive changes
internal/runner/limit.go             continueArgs takes the prompt
internal/delegate/claim.go           new: folder/path claims with flock
internal/delegate/snapshot.go        new: temp-index git trees and diffs
internal/delegate/prompts.go         new: prompts, schemas, git rules, result types
internal/delegate/claude.go          new: caller for `claude -p`
internal/delegate/stats.go           new: stats.jsonl append/read/summary
internal/delegate/delegate.go        new: Options, Deps, Report, Run
cmd/csm/delegar.go                   new: csm delegar CLI
cmd/csm/main.go                      dispatch, usage text, doctor context-mode line
README.md                            + "Delegar tarefas", "context-mode"
```

---

# Phase A — Modo balancear

### Task A1: Urgency score in `usage`

**Files:**
- Modify: `internal/usage/usage.go`
- Test: `internal/usage/usage_test.go`

- [ ] **Step 1: Write the failing tests** (append to `internal/usage/usage_test.go`)

```go
// both is an account with a 5h and a weekly window ("" = no weekly date).
func both(name string, five, seven float64, weeklyReset string) Candidate {
	c := weekly(name, seven, weeklyReset)
	c.Usage.FiveHour = Window{Pct: five}
	return c
}

func balanceNames(c []Candidate, exclude []string, max float64, now time.Time) []string {
	var out []string
	for _, x := range Balance(c, exclude, max, now) {
		out = append(out, x.Name)
	}
	return out
}

func TestBalanceFavorsTokensAboutToExpire(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("longe", 0, 20, "2026-11-12T12:00:00Z"), // 80% left in 144h ≈ 0.56/h
		both("perto", 0, 50, "2026-11-07T12:00:00Z"), // 50% left in 24h ≈ 2.08/h
	}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"perto", "longe"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceFullFiveHourWindowLowersScore(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("longe", 0, 20, "2026-11-12T12:00:00Z"),  // 0.56
		both("perto", 90, 50, "2026-11-07T12:00:00Z"), // 2.08 * 0.1 ≈ 0.21
	}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"longe", "perto"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceSkipsFullExcludedAndUnknown(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("cheia", 96, 10, "2026-11-07T12:00:00Z"),
		both("fora", 0, 10, "2026-11-07T12:00:00Z"),
		{Name: "semdado"},
		both("ok", 0, 10, "2026-11-12T12:00:00Z"),
	}
	if got := balanceNames(c, []string{"fora"}, 95, now); !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceWithoutWeeklyDateCountsAWeek(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		both("semdata", 0, 0, ""),                      // 100% over 168h ≈ 0.595
		both("comdata", 0, 10, "2026-11-12T12:00:00Z"), // 90% over 144h = 0.625
	}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"comdata", "semdata"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBalanceTieKeepsInputOrder(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{both("a", 0, 0, ""), both("b", 0, 0, "")}
	if got := balanceNames(c, nil, 95, now); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `./scripts/go test ./internal/usage/ -run Balance -v`
Expected: FAIL, `undefined: Balance`

- [ ] **Step 3: Implement** (append to `internal/usage/usage.go`; add `"slices"` to its imports)

```go
// Score is how urgently the account should take work: weekly percent left per
// hour until the weekly reset (no date → a full week), scaled by the room left
// in the 5h window, so tokens about to expire go first without draining one
// account's window.
func (u Usage) Score(now time.Time) float64 {
	hours := 168.0
	if t, ok := u.weeklyDeadline(now); ok {
		hours = max(1, t.Sub(now).Hours())
	}
	urgency := (100 - u.SevenDay.At(now)) / hours
	room := (100 - u.FiveHour.At(now)) / 100
	return urgency * room
}

// Balance lists the accounts that may take work, highest Score first: known
// usage, below maxPct, not in exclude. Ties go to lower usage, then input order.
func Balance(c []Candidate, exclude []string, maxPct float64, now time.Time) []Candidate {
	var out []Candidate
	for _, cand := range c {
		if !cand.Usage.Known || slices.Contains(exclude, cand.Name) || cand.Usage.Effective(now) >= maxPct {
			continue
		}
		out = append(out, cand)
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Usage.Score(now), out[j].Usage.Score(now)
		if si != sj {
			return si > sj
		}
		return out[i].Usage.Effective(now) < out[j].Usage.Effective(now)
	})
	return out
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `./scripts/go test ./internal/usage/ -v`
Expected: PASS (all, including the old ones)

- [ ] **Step 5: Commit**

```bash
git add internal/usage/usage.go internal/usage/usage_test.go
git commit -m "feat(usage): urgency score and Balance ranking"
```

### Task A2: Mode, brake and context-mode flag in the registry

**Files:**
- Modify: `internal/registry/registry.go`
- Test: `internal/registry/registry_test.go`

- [ ] **Step 1: Write the failing tests** (append)

```go
func TestModeDefaultsAndValidation(t *testing.T) {
	r := Default()
	if r.ModeOrDefault() != ModeRotation || r.Brake() != 85 || !r.ContextModeRequired() {
		t.Fatalf("defaults: %q %v %v", r.ModeOrDefault(), r.Brake(), r.ContextModeRequired())
	}
	if err := ValidMode(ModeBalance); err != nil {
		t.Fatal(err)
	}
	if err := ValidMode("turbo"); err == nil {
		t.Fatal("turbo must fail")
	}
}

func TestNewFieldsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "csm.json")
	r := Default()
	r.Mode = ModeBalance
	r.BrakePct = 70
	off := false
	r.RequireContextMode = &off
	if err := Save(path, r); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ModeOrDefault() != ModeBalance || got.Brake() != 70 || got.ContextModeRequired() {
		t.Fatalf("%+v", got)
	}
}

func TestLoadRejectsUnknownMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "csm.json")
	if err := os.WriteFile(path, []byte(`{"mode":"turbo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "turbo") {
		t.Fatalf("err %v", err)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/registry/ -v`
Expected: FAIL, `undefined: ModeRotation`

- [ ] **Step 3: Implement**

In `internal/registry/registry.go`, add to the `Registry` struct after `NoRotation`:

```go
	// Mode is how csm run picks accounts: ModeRotation (default) or ModeBalance.
	Mode string `json:"mode,omitempty"`
	// BrakePct: csm delegar only gives work to accounts whose 5h window is below it.
	BrakePct float64 `json:"brakePct,omitempty"`
	// RequireContextMode: csm delegar refuses to run without context-mode (nil → true).
	RequireContextMode *bool `json:"requireContextMode,omitempty"`
```

Add after `ValidName`:

```go
const (
	ModeRotation = "rodizio"
	ModeBalance  = "balancear"
	defaultBrake = 85
)

func ValidMode(s string) error {
	if s != ModeRotation && s != ModeBalance {
		return fmt.Errorf("modo inválido %q: use %s ou %s", s, ModeRotation, ModeBalance)
	}
	return nil
}

func (r Registry) ModeOrDefault() string {
	if r.Mode == "" {
		return ModeRotation
	}
	return r.Mode
}

func (r Registry) Brake() float64 {
	if r.BrakePct <= 0 {
		return defaultBrake
	}
	return r.BrakePct
}

func (r Registry) ContextModeRequired() bool {
	return r.RequireContextMode == nil || *r.RequireContextMode
}
```

In `Load`, right after the `json.Unmarshal` error check, add:

```go
	if r.Mode != "" {
		if err := ValidMode(r.Mode); err != nil {
			return Registry{}, fmt.Errorf("csm.json inválido: %w", err)
		}
	}
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./internal/registry/ -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/registry/
git commit -m "feat(registry): mode, brake and context-mode settings"
```

### Task A3: Runner picks by mode

**Files:**
- Modify: `internal/runner/runner.go` (struct `Runner`, `pickNext`, `Auto`)
- Test: `internal/runner/runner_test.go`

- [ ] **Step 1: Write the failing tests** (append to `internal/runner/runner_test.go`)

```go
// fiveAndWeeklyJSON sets both windows; the 5h one resets in 3h.
func fiveAndWeeklyJSON(five, seven float64, weekly time.Duration) string {
	return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":1,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q},"seven_day":{"utilization":%v,"resets_at":%q}}}}`,
		five, now.Add(3*time.Hour).Format(time.RFC3339), seven, now.Add(weekly).Format(time.RFC3339))
}

// conta2's week ends first but its 5h window is nearly full: rodízio opens
// it, balancear prefers the primary's free window.
func setupBalanceCase(t *testing.T) (Runner, string) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), fiveAndWeeklyJSON(10, 0, 144*time.Hour))       // 0.625
	writeFile(t, r.P.ProfileJSON("conta2"), fiveAndWeeklyJSON(90, 50, 24*time.Hour)) // 0.208
	return r, log
}

func TestAutoBalanceOpensHighestScore(t *testing.T) {
	r, log := setupBalanceCase(t)
	r.Mode = registry.ModeBalance
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "primary ") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoRotationStillOpensSoonestWeekly(t *testing.T) {
	r, log := setupBalanceCase(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], r.P.ProfileDir("conta2")+" ") {
		t.Fatalf("got %q", got)
	}
}

func TestBalanceModeComesFromRegistry(t *testing.T) {
	r, log := setupBalanceCase(t)
	r.Reg.Mode = registry.ModeBalance
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || !strings.HasPrefix(got[0], "primary ") {
		t.Fatalf("got %q", got)
	}
}

func TestLimitSwitchInBalanceUsesScore(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), fiveAndWeeklyJSON(80, 50, 24*time.Hour)) // 0.42
	addProfile(t, &r, "conta3", true, fiveAndWeeklyJSON(0, 0, 144*time.Hour))       // 0.69
	r.Mode = registry.ModeBalance
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	r.Prompt = noPrompt(t)
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	if len(got) != 2 || !strings.HasPrefix(got[1], r.P.ProfileDir("conta3")+" ") {
		t.Fatalf("got %q", got)
	}
}
```

Note: `TestLimitSwitchInBalanceUsesScore` opens on the primary because its weekly reset (3h, from `usageJSON`) is soonest *and* its score is highest; the switch then picks conta3 by score, where rodízio would pick conta2 (sooner weekly reset).

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/runner/ -run 'Balance|RotationStill' -v`
Expected: FAIL, `r.Mode undefined`

- [ ] **Step 3: Implement**

In `internal/runner/runner.go`, add to the `Runner` struct after `LimitPoll`:

```go
	// Mode overrides the registry's mode for this run ("" → Reg.ModeOrDefault()).
	Mode string
```

Add after `pool`:

```go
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
```

In `pickNext`, replace both `usage.Next(cands, current, r.Reg.WarnThreshold, now)` calls with `r.pick(cands, current, now)`.

In `Auto`, replace `first, ok := usage.Next(pool, "", r.Reg.WarnThreshold, now)` with `first, ok := r.pick(pool, "", now)`.

- [ ] **Step 4: Run all runner tests**

Run: `./scripts/go test ./internal/runner/ -v`
Expected: PASS (old tests unchanged: default mode is rodízio)

- [ ] **Step 5: Commit**

```bash
git add internal/runner/
git commit -m "feat(runner): pick accounts by mode (rodizio or balancear)"
```

### Task A4: CLI — `csm modo`, `run --balancear/--rodizio`, status mode line

**Files:**
- Modify: `cmd/csm/main.go`
- Test: `cmd/csm/main_test.go`

- [ ] **Step 1: Write the failing tests** (append to `cmd/csm/main_test.go`)

```go
func TestModeCommand(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	a := &app{p: paths.Paths{Home: dir}, reg: registry.Default(), out: out}
	if code, err := a.mode([]string{"balancear"}); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	got, err := registry.Load(a.p.Registry())
	if err != nil || got.ModeOrDefault() != registry.ModeBalance {
		t.Fatalf("saved %+v err %v", got, err)
	}
	if code, _ := a.mode([]string{"turbo"}); code != 2 {
		t.Fatalf("turbo code %d", code)
	}
	if code, _ := a.mode([]string{"a", "b"}); code != 2 {
		t.Fatalf("two args code %d", code)
	}
	if !strings.Contains(out.String(), "modo: balancear") {
		t.Fatalf("out %q", out.String())
	}
}

func TestRunMode(t *testing.T) {
	mode, rest := runMode([]string{"--balancear", "--model", "opus"})
	if mode != registry.ModeBalance || !reflect.DeepEqual(rest, []string{"--model", "opus"}) {
		t.Fatalf("%q %q", mode, rest)
	}
	mode, rest = runMode([]string{"--rodizio"})
	if mode != registry.ModeRotation || len(rest) != 0 {
		t.Fatalf("%q %q", mode, rest)
	}
	mode, rest = runMode([]string{"--continue"})
	if mode != "" || !reflect.DeepEqual(rest, []string{"--continue"}) {
		t.Fatalf("%q %q", mode, rest)
	}
}

func TestModeLine(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	mk := func(name string, five, seven float64, weekly time.Duration) usage.Candidate {
		return usage.Candidate{Name: name, Usage: usage.Usage{Known: true,
			FiveHour: usage.Window{Pct: five}, SevenDay: usage.Window{Pct: seven, ResetsAt: now.Add(weekly)}}}
	}
	c := []usage.Candidate{mk("principal", 10, 0, 144*time.Hour), mk("conta2", 90, 50, 24*time.Hour)}
	reg := registry.Default()
	if got := modeLine(reg, c, now); got != "Modo: rodizio. Ordem agora: conta2, principal" {
		t.Fatalf("rodizio: %q", got)
	}
	reg.Mode = registry.ModeBalance
	if got := modeLine(reg, c, now); got != "Modo: balancear. Ordem agora: principal, conta2" {
		t.Fatalf("balancear: %q", got)
	}
	if got := modeLine(reg, nil, now); got != "Modo: balancear. Ordem agora: nenhuma conta disponível" {
		t.Fatalf("empty: %q", got)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./cmd/csm/ -v`
Expected: FAIL, `a.mode undefined`

- [ ] **Step 3: Implement** in `cmd/csm/main.go`

In the `switch` in `run`, add after the `"rodizio"` case:

```go
	case "modo":
		code, err = a.mode(rest)
```

Replace `runAuto`:

```go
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
```

In `status`, replace `writeStatus(a.out, rows, time.Now(), a.reg.WarnThreshold)` with:

```go
	now := time.Now()
	writeStatus(a.out, rows, now, a.reg.WarnThreshold)
	var cands []usage.Candidate
	for _, r := range rows {
		if !r.NoRotation {
			cands = append(cands, usage.Candidate{Name: r.Name, Usage: r.Usage})
		}
	}
	fmt.Fprintln(a.out)
	fmt.Fprintln(a.out, modeLine(a.reg, cands, now))
```

In `usageText`, replace the `csm run [args]` entry (two lines) with:

```
  csm run [--balancear|--rodizio] [args]
                              abre na conta escolhida pelo modo e, ao bater o
                              limite, continua sozinho na próxima
  csm modo [rodizio|balancear] mostra ou muda como o csm escolhe a conta
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./cmd/csm/ -v && ./scripts/go vet ./...`
Expected: PASS, no vet output

- [ ] **Step 5: Commit**

```bash
git add cmd/csm/
git commit -m "feat(cli): csm modo, run --balancear/--rodizio and mode in status"
```

### Task A5: README for modo balancear, full check

**Files:**
- Modify: `README.md`

- [ ] **Step 1: Add to the "Uso" command block** (after `csm rodizio adm off ...`):

```
csm modo balancear    # padrão: espalha o uso pela urgência (rodizio volta ao padrão antigo)
csm run --balancear   # só nesta execução
```

- [ ] **Step 2: Add a section after "### Rodízio"**

```markdown
### Modo balancear

Em vez de usar uma conta até o limite, o `csm run` abre na conta com maior
urgência: quanto do limite semanal sobra por hora até o reset, vezes a folga
da janela de 5h. Uma conta que vence amanhã com 50% livre vai antes de uma que
vence em 6 dias; uma conta com a janela de 5h quase cheia cede a vez.

- `csm modo balancear` vira o padrão; `csm modo rodizio` volta ao rodízio.
- `csm run --balancear` / `--rodizio` vale só para aquela execução.
- `csm status` mostra o modo e a ordem em que as contas seriam abertas agora.
- O balanceamento escolhe a conta ao abrir e ao trocar no limite. Ele nunca
  troca uma conversa aberta só para balancear: o cache de prompt é por conta,
  e a conta nova teria de reler o contexto inteiro.
```

- [ ] **Step 3: Full test run**

Run: `./scripts/go test ./... && ./scripts/go vet ./...`
Expected: all packages `ok`

- [ ] **Step 4: Commit**

```bash
git add README.md
git commit -m "docs: modo balancear"
```

Phase A is complete and usable on its own. Stop here for review/merge if desired.

---

# Phase B — `csm delegar`

### Task B1: Paths and context-mode detection

**Files:**
- Modify: `internal/paths/paths.go`, `internal/paths/paths_test.go`
- Create: `internal/claudejson/contextmode.go`, `internal/claudejson/contextmode_test.go`

- [ ] **Step 1: Write the failing tests**

Append to `internal/paths/paths_test.go`:

```go
func TestDelegarPaths(t *testing.T) {
	p := Paths{Home: "/h"}
	if p.DelegarDir() != "/h/.claude-profiles/.delegar" || p.RunsDir() != "/h/.claude-profiles/.delegar/runs" ||
		p.StatsPath() != "/h/.claude-profiles/.delegar/stats.jsonl" {
		t.Fatalf("%s %s %s", p.DelegarDir(), p.RunsDir(), p.StatsPath())
	}
}
```

Create `internal/claudejson/contextmode_test.go`:

```go
package claudejson

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCM(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestContextModePlugin(t *testing.T) {
	dir := t.TempDir()
	prim := filepath.Join(dir, ".claude")
	writeCM(t, filepath.Join(prim, "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"context-mode@claude-context-mode":[{}],"other@x":[{}]}}`)
	writeCM(t, filepath.Join(prim, "settings.json"), `{"enabledPlugins":{"context-mode@claude-context-mode":true}}`)
	if how, st := ContextMode(prim, filepath.Join(dir, "none.json"), dir); how != "plugin" || st != CMPresent {
		t.Fatalf("%q %v", how, st)
	}
	writeCM(t, filepath.Join(prim, "settings.json"), `{"enabledPlugins":{"context-mode@claude-context-mode":false}}`)
	if _, st := ContextMode(prim, filepath.Join(dir, "none.json"), dir); st != CMAbsent {
		t.Fatalf("disabled plugin: %v", st)
	}
}

func TestContextModeMCP(t *testing.T) {
	cases := map[string]func(dir, cfg, cwd string){
		"user": func(dir, cfg, cwd string) { writeCM(t, cfg, `{"mcpServers":{"context-mode":{}}}`) },
		"project": func(dir, cfg, cwd string) {
			writeCM(t, cfg, `{"projects":{"`+cwd+`":{"mcpServers":{"context-mode":{}}}}}`)
		},
		"mcp.json": func(dir, cfg, cwd string) { writeCM(t, filepath.Join(cwd, ".mcp.json"), `{"mcpServers":{"context-mode":{}}}`) },
	}
	for name, setup := range cases {
		dir := t.TempDir()
		cfg, cwd := filepath.Join(dir, "cfg.json"), filepath.Join(dir, "proj")
		setup(dir, cfg, cwd)
		if how, st := ContextMode(filepath.Join(dir, ".claude"), cfg, cwd); how != "mcp" || st != CMPresent {
			t.Errorf("%s: %q %v", name, how, st)
		}
	}
}

func TestContextModeAbsentAndUnknown(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "cfg.json")
	writeCM(t, cfg, `{"mcpServers":{"other":{}}}`)
	if _, st := ContextMode(filepath.Join(dir, ".claude"), cfg, dir); st != CMAbsent {
		t.Fatalf("absent: %v", st)
	}
	writeCM(t, cfg, `{`)
	if _, st := ContextMode(filepath.Join(dir, ".claude"), cfg, dir); st != CMUnknown {
		t.Fatalf("broken: %v", st)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/paths/ ./internal/claudejson/ -v`
Expected: FAIL, `p.DelegarDir undefined`, `undefined: ContextMode`

- [ ] **Step 3: Implement**

Append to `internal/paths/paths.go`:

```go
// DelegarDir holds csm delegar's runs, claims and stats (a dot name, so it
// can never collide with a profile name).
func (p Paths) DelegarDir() string { return filepath.Join(p.ProfilesRoot(), ".delegar") }
func (p Paths) RunsDir() string    { return filepath.Join(p.DelegarDir(), "runs") }
func (p Paths) StatsPath() string  { return filepath.Join(p.DelegarDir(), "stats.jsonl") }
```

Create `internal/claudejson/contextmode.go`:

```go
package claudejson

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// CMState is whether context-mode is set up for an account.
type CMState int

const (
	CMUnknown CMState = iota // a file csm reads could not be parsed
	CMAbsent
	CMPresent
)

const cmName = "context-mode"

// ContextMode looks for context-mode as an enabled plugin (shared by every
// account through the primary's plugins folder and settings.json) or as an
// MCP server in the account's .claude.json (user level or this folder's
// project entry) or in the folder's .mcp.json; how is "plugin" or "mcp".
// These are Claude Code's internal files: a parse error means unknown, never
// a failure.
func ContextMode(primaryDir, configJSON, cwd string) (how string, state CMState) {
	broken := false
	read := func(path string) map[string]json.RawMessage {
		m, err := readMap(path)
		if err != nil {
			broken = true
		}
		return m
	}
	var plugins, enabled map[string]json.RawMessage
	_ = json.Unmarshal(read(filepath.Join(primaryDir, "plugins", "installed_plugins.json"))["plugins"], &plugins)
	_ = json.Unmarshal(read(filepath.Join(primaryDir, "settings.json"))["enabledPlugins"], &enabled)
	for k := range plugins {
		if strings.HasPrefix(k, cmName+"@") && string(enabled[k]) == "true" {
			return "plugin", CMPresent
		}
	}
	cfg := read(configJSON)
	var projects map[string]map[string]json.RawMessage
	_ = json.Unmarshal(cfg["projects"], &projects)
	if hasKey(cfg["mcpServers"], cmName) || hasKey(projects[cwd]["mcpServers"], cmName) ||
		hasKey(read(filepath.Join(cwd, ".mcp.json"))["mcpServers"], cmName) {
		return "mcp", CMPresent
	}
	if broken {
		return "", CMUnknown
	}
	return "", CMAbsent
}

func hasKey(raw json.RawMessage, key string) bool {
	var m map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &m) == nil && m[key] != nil
}
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./internal/paths/ ./internal/claudejson/ -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/paths/ internal/claudejson/
git commit -m "feat: delegar paths and context-mode detection"
```

### Task B2: `internal/runs` — on-disk state of detached runs

**Files:**
- Create: `internal/runs/runs.go`, `internal/runs/runs_test.go`

- [ ] **Step 1: Write the failing tests** — `internal/runs/runs_test.go`

```go
package runs

import (
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func ids(ms []Meta) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

func TestStoreLifecycle(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, m := range []Meta{
		{ID: "b", Session: "s1", Cwd: "/p", State: Done, StartedAt: t0.Add(time.Minute)},
		{ID: "a", Session: "s1", Cwd: "/p", State: Running, PID: os.Getpid(), StartedAt: t0},
		{ID: "c", Session: "s2", Cwd: "/q", State: Delivered, StartedAt: t0.Add(-10 * 24 * time.Hour)},
	} {
		if err := s.Create(m); err != nil {
			t.Fatal(err)
		}
	}
	if got := ids(s.List()); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Fatalf("list %v", got)
	}
	if got := ids(s.Pending("s1")); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("pending %v", got)
	}
	if got := ids(s.Pending("")); len(got) != 0 {
		t.Fatalf("pending without session %v", got)
	}
	if got := ids(s.Running("/p")); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("running %v", got)
	}
	if err := s.Update("b", func(m *Meta) { m.State = Delivered }); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Pending("s1")); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("pending after delivery %v", got)
	}
	s.Cleanup(t0, 7*24*time.Hour)
	if got := ids(s.List()); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("after cleanup %v", got)
	}
	info, err := os.Stat(s.MetaPath("a"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("meta perm %v %v", info, err)
	}
	if _, err := s.Load("nada"); err == nil {
		t.Fatal("missing run must fail")
	}
}

func TestResultFallsBackToLog(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	m := Meta{ID: "x", State: Running}
	if err := s.Create(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.LogPath("x"), []byte("linha1\nboom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, code := s.Result(m); code != 1 || !strings.Contains(text, "ERRO") || !strings.Contains(text, "boom") {
		t.Fatalf("%d %q", code, text)
	}
	if err := WriteFile(s.ReportPath("x"), []byte("csm delegar: APROVADO\n")); err != nil {
		t.Fatal(err)
	}
	if text, code := s.Result(m); code != 0 || text != "csm delegar: APROVADO\n" {
		t.Fatalf("%d %q", code, text)
	}
}

func TestSpawnDetachesAndWaitSeesExit(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "echo oi; sleep 0.2"}, os.Environ(), t.TempDir(), s.LogPath("x"))
	if err != nil {
		t.Fatal(err)
	}
	if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
		t.Fatalf("pgid %d err %v, want own group %d", pgid, err, pid)
	}
	m, err := s.Wait("x", exited, 10*time.Millisecond)
	if err != nil || m.State != Running { // the script never marked itself done
		t.Fatalf("%+v %v", m, err)
	}
	if text, _ := s.Result(m); !strings.Contains(text, "oi") {
		t.Fatalf("log not captured: %q", text)
	}
}

func TestWaitReturnsWhenDone(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = s.Update("x", func(m *Meta) { m.State, m.ExitCode = Done, 1 })
	}()
	m, err := s.Wait("x", make(chan struct{}), 5*time.Millisecond)
	if err != nil || m.State != Done || m.ExitCode != 1 {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestCancelStopsTheGroup(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "sleep 30 & wait"}, os.Environ(), t.TempDir(), s.LogPath("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update("x", func(m *Meta) { m.PID = pid }); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel("x"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after cancel")
	}
	if m, _ := s.Load("x"); m.State != Cancelled {
		t.Fatalf("state %q", m.State)
	}
	if err := s.Cancel("x"); err == nil {
		t.Fatal("second cancel must fail")
	}
}

func TestReady(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "true"}, os.Environ(), t.TempDir(), s.Dir+"/log")
	if err != nil {
		t.Fatal(err)
	}
	<-exited
	cases := []struct {
		m    Meta
		want bool
	}{
		{Meta{State: Running}, false},
		{Meta{State: Running, PID: os.Getpid()}, false},
		{Meta{State: Running, PID: pid}, true},
		{Meta{State: Done}, true},
	}
	for _, c := range cases {
		if got := s.Ready(c.m); got != c.want {
			t.Errorf("%+v: got %v", c.m, got)
		}
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/runs/ -v`
Expected: FAIL, package has no Go files / undefined symbols

- [ ] **Step 3: Implement** — `internal/runs/runs.go`

```go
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
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./internal/runs/ -v -race`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/runs/
git commit -m "feat(runs): on-disk state for detached delegations"
```

### Task B3: Runner exports for delegate

**Files:**
- Create: `internal/runner/export.go`, `internal/runner/export_test.go`

- [ ] **Step 1: Write the failing test** — `internal/runner/export_test.go`

```go
package runner

import (
	"path/filepath"
	"testing"
)

func TestLimitHit(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "m.json")
	if LimitHit(marker) {
		t.Fatal("missing marker is not a limit")
	}
	writeFile(t, marker, `{"hook_event_name":"StopFailure","session_id":"x","transcript_path":""}`)
	if !LimitHit(marker) {
		t.Fatal("StopFailure is a limit")
	}
	if s, err := HookSettings(marker); err != nil || s == "" {
		t.Fatalf("%q %v", s, err)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/runner/ -run LimitHit -v`
Expected: FAIL, `undefined: LimitHit`

- [ ] **Step 3: Implement** — `internal/runner/export.go`

```go
package runner

import (
	"time"

	"claude-subscription-manager/internal/usage"
)

// What csm delegar reuses from run's account handling.

// HookSettings is the --settings value that makes Claude write each turn's
// end to marker.
func HookSettings(marker string) (string, error) { return hookSettings(marker) }

// LimitHit reports whether marker holds a turn that ended on the usage limit.
func LimitHit(marker string) bool {
	ev, ok := readMarker(marker)
	return ok && ev.limited()
}

func (r Runner) Env(name string) []string                 { return r.env(name) }
func (r Runner) Pool(first string) []usage.Candidate      { return r.pool(first) }
func (r Runner) CarryTrust(from, to string)               { r.carryTrust(from, to) }
func (r Runner) RefreshStale()                            { r.refreshStale() }
func (r Runner) NoAccountMsg(pool []usage.Candidate, now time.Time) string {
	return r.noAccountMsg(pool, now)
}
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./internal/runner/ -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/runner/export.go internal/runner/export_test.go
git commit -m "feat(runner): export helpers reused by csm delegar"
```

### Task B4: Claims — who works on which folders

**Files:**
- Create: `internal/delegate/claim.go`, `internal/delegate/claim_test.go`

- [ ] **Step 1: Write the failing tests** — `internal/delegate/claim_test.go`

```go
package delegate

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func testClaims(t *testing.T) Claims {
	return Claims{File: filepath.Join(t.TempDir(), "claims.json"), Poll: 5 * time.Millisecond,
		Alive: func(pid int) bool { return pid != 999 }}
}

func TestOverlaps(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{".", "src", true}, {"src", ".", true}, {"src", "src", true},
		{"src", "src/a", true}, {"src/a", "src", true},
		{"src", "srcx", false}, {"a", "b", false},
	}
	for _, c := range cases {
		if got := overlaps(c.a, c.b); got != c.want {
			t.Errorf("overlaps(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestNormalizeAndWithin(t *testing.T) {
	if got := normalize([]string{" ./src/ ", "", "lib"}); !reflect.DeepEqual(got, []string{"src", "lib"}) {
		t.Fatalf("%q", got)
	}
	if got := normalize(nil); !reflect.DeepEqual(got, []string{"."}) {
		t.Fatalf("%q", got)
	}
	if !within("src/a.go", []string{"src"}) || within("srcx/a.go", []string{"src"}) || !within("x", nil) {
		t.Fatal("within")
	}
}

func TestTakeWholeFolderWaitsForRelease(t *testing.T) {
	c := testClaims(t)
	release, err := c.Take(1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan string, 1)
	got := make(chan struct{})
	go func() {
		r2, err := c.Take(2, []string{"a"}, func(p string) { waited <- p })
		if err == nil {
			r2()
		}
		close(got)
	}()
	if p := <-waited; p != "a" {
		t.Fatalf("waited on %q", p)
	}
	select {
	case <-got:
		t.Fatal("took a claim that overlaps the whole folder")
	case <-time.After(30 * time.Millisecond):
	}
	release()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("never got the claim after release")
	}
}

func TestTakeDistinctPathsTogether(t *testing.T) {
	c := testClaims(t)
	if _, err := c.Take(1, []string{"a"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Take(2, []string{"b"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := c.Others(1); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("others %q", got)
	}
}

func TestDeadClaimIsDropped(t *testing.T) {
	c := testClaims(t)
	if err := os.WriteFile(c.File, []byte(`[{"pid":999,"paths":["."]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.Take(1, nil, nil); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("dead claim blocked")
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/delegate/ -run 'Overlaps|Normalize|Take|Dead' -v`
Expected: FAIL, undefined symbols

- [ ] **Step 3: Implement** — `internal/delegate/claim.go`

```go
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
	File  string
	Poll  time.Duration
	Alive func(pid int) bool
}

type claim struct {
	PID   int      `json:"pid"`
	Paths []string `json:"paths"`
}

// ClaimsFor is the claims file of the project folder cwd.
func ClaimsFor(dir, cwd string) Claims {
	sum := sha1.Sum([]byte(cwd))
	return Claims{File: filepath.Join(dir, fmt.Sprintf("claims-%x.json", sum[:6])), Poll: 2 * time.Second, Alive: runs.Alive}
}

// Take waits until no live claim overlaps paths (none = the whole folder),
// then records pid's claim. onWait is called once if it has to wait.
func (c Claims) Take(pid int, paths []string, onWait func(path string)) (func(), error) {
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
			return append(cs, claim{PID: pid, Paths: want})
		})
		if err != nil {
			return nil, err
		}
		if conflict == "" {
			return func() {
				_ = c.edit(func(cs []claim) []claim {
					return slices.DeleteFunc(cs, func(x claim) bool { return x.PID == pid })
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

// Others lists the paths claimed by live delegations other than pid.
func (c Claims) Others(pid int) []string {
	var out []string
	_ = c.edit(func(cs []claim) []claim {
		for _, x := range cs {
			if x.PID != pid {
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
	cs = slices.DeleteFunc(cs, func(x claim) bool { return !c.Alive(x.PID) })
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
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./internal/delegate/ -v -race`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/delegate/claim.go internal/delegate/claim_test.go
git commit -m "feat(delegate): folder claims so delegations never share files"
```

### Task B5: Fake `claude -p` and test fixture

**Files:**
- Create: `internal/fakeclaude/fakeclaude.go`, `internal/delegate/delegate.go` (types only for now), `internal/delegate/fixture_test.go`

- [ ] **Step 1: Create the stand-in** — `internal/fakeclaude/fakeclaude.go`

```go
// Package fakeclaude is a shell stand-in for `claude -p`, used by tests.
//
// Each call bumps $CSM_FAKE_DIR/n and logs "config-dir|args" to
// $CSM_FAKE_DIR/log (newlines in args become spaces). For call N it then runs
// $CSM_FAKE_DIR/N.sh if present (in the working dir), and either writes a
// limit marker (N.limit present) or prints N.json.
package fakeclaude

const Script = `#!/bin/sh
d="$CSM_FAKE_DIR"
n=$(cat "$d/n" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$d/n"
settings=""; prev=""
for a in "$@"; do
  if [ "$prev" = "--settings" ]; then settings="$a"; fi
  prev="$a"
done
printf '%s|%s\n' "${CLAUDE_CONFIG_DIR:-primary}" "$(printf '%s ' "$@" | tr '\n' ' ')" >> "$d/log"
if [ -f "$d/$n.sh" ]; then sh "$d/$n.sh"; fi
if [ -f "$d/$n.limit" ]; then
  marker=$(printf '%s' "$settings" | sed -n "s/.*'\(.*\)'.*/\1/p")
  printf '{"hook_event_name":"StopFailure","session_id":"x","transcript_path":""}' > "$marker"
  echo '{"is_error":true,"result":"limit"}'
  exit 1
fi
if [ -f "$d/$n.json" ]; then cat "$d/$n.json"; else echo '{"is_error":false,"result":"sem resposta"}'; fi
`

// Reply is a claude -p --output-format json result carrying structured.
func Reply(structured string) string {
	return `{"is_error":false,"result":"","session_id":"s","total_cost_usd":0.01,` +
		`"usage":{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":5,"cache_creation_input_tokens":7},` +
		`"structured_output":` + structured + `}`
}
```

- [ ] **Step 2: Create the fixture** — `internal/delegate/fixture_test.go`

```go
package delegate

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/fakeclaude"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
	"claude-subscription-manager/internal/runner"
)

var testNow = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

const (
	workerOK = `{"feito":true,"resumo":"criei b.txt","duvidas":[]}`
	approve  = `{"aprovado":true,"problemas":[]}`
)

type fixture struct {
	t    *testing.T
	home string
	repo string
	fake string
	bin  string
	r    runner.Runner
}

func mustWrite(t *testing.T, path, s string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), perm); err != nil {
		t.Fatal(err)
	}
}

// newFixture: home with principal + conta2 (equal, fresh usage), a git repo
// with one commit, and the fake claude.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	home := t.TempDir()
	f := &fixture{t: t, home: home, repo: filepath.Join(home, "repo"), fake: filepath.Join(home, "fake"),
		bin: filepath.Join(home, "claude")}
	mustWrite(t, f.bin, fakeclaude.Script, 0o755)
	if err := os.MkdirAll(f.fake, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CSM_FAKE_DIR", f.fake)
	p := paths.Paths{Home: home}
	reg := registry.Default()
	if err := reg.Add("conta2"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.ProfileDir("conta2"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.r = runner.Runner{P: p, Reg: reg, ClaudeBin: f.bin, Cwd: f.repo, Out: io.Discard,
		Now: func() time.Time { return testNow }, Notify: func(string, string) {}, Prompt: func(string) bool { return false }}
	f.usage("principal", 10, 0, 144*time.Hour)
	f.usage("conta2", 10, 0, 144*time.Hour)
	mustWrite(t, filepath.Join(f.repo, "a.txt"), "a\n", 0o644)
	f.git("init", "-q")
	f.git("add", "a.txt")
	f.git("commit", "-qm", "init")
	return f
}

func (f *fixture) usage(name string, five, seven float64, weekly time.Duration) {
	json := fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":%d,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q},"seven_day":{"utilization":%v,"resets_at":%q}}}}`,
		testNow.UnixMilli(), five, testNow.Add(3*time.Hour).Format(time.RFC3339), seven, testNow.Add(weekly).Format(time.RFC3339))
	mustWrite(f.t, f.r.P.ConfigJSON(name, f.r.Reg.IsPrimary(name)), json, 0o600)
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = f.repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// reply sets the structured output of the fake's n-th call.
func (f *fixture) reply(n int, structured string) {
	mustWrite(f.t, filepath.Join(f.fake, fmt.Sprintf("%d.json", n)), fakeclaude.Reply(structured), 0o600)
}

// script runs sh in the project folder at the fake's n-th call.
func (f *fixture) script(n int, sh string) {
	mustWrite(f.t, filepath.Join(f.fake, fmt.Sprintf("%d.sh", n)), sh, 0o600)
}

// limit makes the fake's n-th call end on the usage limit.
func (f *fixture) limit(n int) { mustWrite(f.t, filepath.Join(f.fake, fmt.Sprintf("%d.limit", n)), "", 0o600) }

// calls is one "config-dir|args" line per claude call.
func (f *fixture) calls() []string {
	b, _ := os.ReadFile(filepath.Join(f.fake, "log"))
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (f *fixture) deps() Deps {
	return Deps{R: f.r, Bin: f.bin, Log: io.Discard, Stats: filepath.Join(f.home, "stats.jsonl"), TaskID: "t1"}
}

func (f *fixture) acct(name string) string {
	if f.r.Reg.IsPrimary(name) {
		return "primary"
	}
	return f.r.P.ProfileDir(name)
}
```

- [ ] **Step 3: Create `internal/delegate/delegate.go` with the types the fixture needs** (Task B10 fills in the rest of this file)

```go
package delegate

import (
	"io"

	"claude-subscription-manager/internal/runner"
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
	Skip           []string `json:"skip,omitempty"` // accounts without context-mode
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
```

- [ ] **Step 4: Check it compiles**

Run: `./scripts/go vet ./internal/fakeclaude/ ./internal/delegate/ && ./scripts/go test ./internal/delegate/`
Expected: no vet output; tests `ok`

- [ ] **Step 5: Commit**

```bash
git add internal/fakeclaude/ internal/delegate/delegate.go internal/delegate/fixture_test.go
git commit -m "test(delegate): fake claude -p and fixture"
```

### Task B6: Git snapshots with a temp index

**Files:**
- Create: `internal/delegate/snapshot.go`, `internal/delegate/snapshot_test.go`

- [ ] **Step 1: Write the failing test** — `internal/delegate/snapshot_test.go`

```go
package delegate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotsSeeOnlyNewChangesAndLeaveUserStateAlone(t *testing.T) {
	f := newFixture(t)
	// The user's own work: one staged change, one untracked file.
	mustWrite(t, filepath.Join(f.repo, "a.txt"), "a mudado\n", 0o644)
	f.git("add", "a.txt")
	mustWrite(t, filepath.Join(f.repo, "rascunho.txt"), "x\n", 0o644)
	staged := f.git("diff", "--cached", "--name-only")

	if !IsRepo(f.repo) || IsRepo(t.TempDir()) {
		t.Fatal("IsRepo")
	}
	a, err := Tree(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(f.repo, "src", "b.txt"), "b\n", 0o644)
	mustWrite(t, filepath.Join(f.repo, "fora.txt"), "c\n", 0o644)
	b, err := Tree(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	names, err := Changed(f.repo, a, b)
	if err != nil || strings.Join(names, ",") != "fora.txt,src/b.txt" {
		t.Fatalf("changed %q %v", names, err)
	}
	diff, err := Diff(f.repo, a, b, []string{"src"})
	if err != nil || !strings.Contains(diff, "src/b.txt") || strings.Contains(diff, "fora.txt") {
		t.Fatalf("diff %q %v", diff, err)
	}
	if stat, err := DiffStat(f.repo, a, b, nil); err != nil || !strings.Contains(stat, "2 files changed") {
		t.Fatalf("stat %q %v", stat, err)
	}
	if got := f.git("diff", "--cached", "--name-only"); got != staged {
		t.Fatalf("user index changed: %q", got)
	}
	if got := f.git("stash", "list"); got != "" {
		t.Fatalf("stash %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.repo, "rascunho.txt")); err != nil {
		t.Fatal(err)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/delegate/ -run Snapshots -v`
Expected: FAIL, `undefined: IsRepo`

- [ ] **Step 3: Implement** — `internal/delegate/snapshot.go`

```go
package delegate

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// git runs git in dir with extra env vars.
func git(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func IsRepo(dir string) bool {
	out, err := git(dir, nil, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

// Tree writes the whole working tree (tracked, changed and untracked files,
// minus .gitignore) as a git tree through a temporary index, so the user's
// index, branch and stash are never touched. It returns the tree hash.
func Tree(dir string) (string, error) {
	f, err := os.CreateTemp("", "csm-index-*")
	if err != nil {
		return "", err
	}
	index := f.Name()
	f.Close()
	os.Remove(index) // git creates it
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	_, _ = git(dir, env, "read-tree", "HEAD") // speeds up add -A; fails before the first commit
	if _, err := git(dir, env, "add", "-A"); err != nil {
		return "", err
	}
	out, err := git(dir, env, "write-tree")
	return strings.TrimSpace(out), err
}

// Diff, DiffStat and Changed compare two trees, with paths relative to dir.
func Diff(dir, a, b string, paths []string) (string, error) {
	return git(dir, nil, append([]string{"diff", "--relative", a, b, "--"}, paths...)...)
}

func DiffStat(dir, a, b string, paths []string) (string, error) {
	out, err := git(dir, nil, append([]string{"diff", "--stat", "--relative", a, b, "--"}, paths...)...)
	return strings.TrimRight(out, "\n"), err
}

func Changed(dir, a, b string) ([]string, error) {
	out, err := git(dir, nil, "diff", "--name-only", "--relative", a, b)
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./internal/delegate/ -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/delegate/snapshot.go internal/delegate/snapshot_test.go
git commit -m "feat(delegate): git snapshots through a temp index"
```

### Task B7: Prompts, schemas, git rules

**Files:**
- Create: `internal/delegate/prompts.go`, `internal/delegate/prompts_test.go`

- [ ] **Step 1: Write the failing tests** — `internal/delegate/prompts_test.go`

```go
package delegate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSchemasAreValidJSON(t *testing.T) {
	for _, s := range []string{workerSchema, validatorSchema} {
		if !json.Valid([]byte(s)) {
			t.Fatalf("invalid schema %s", s)
		}
	}
}

func TestGitRulesCoverBareAndArgs(t *testing.T) {
	for _, want := range []string{"Bash(git stash)", "Bash(git stash *)", "Bash(git commit *)", "Bash(git add)"} {
		if !slices.Contains(gitRules, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestWorkerPromptScope(t *testing.T) {
	if p := workerPrompt("faça X", []string{"src", "lib"}); !strings.Contains(p, "Mexa só em: src, lib.") || !strings.HasSuffix(p, "TAREFA:\nfaça X") {
		t.Fatalf("%q", p)
	}
	if p := workerPrompt("faça X", nil); !strings.Contains(p, "Mexa só no que a tarefa precisa.") {
		t.Fatalf("%q", p)
	}
}

func TestDiffBlock(t *testing.T) {
	trees := [2]string{"aaa", "bbb"}
	if got := diffBlock("", trees, false); !strings.Contains(got, "Sem diff") {
		t.Fatal(got)
	}
	if got := diffBlock("", trees, true); !strings.Contains(got, "vazio") {
		t.Fatal(got)
	}
	long := strings.Repeat("x", maxDiff+10)
	if got := diffBlock(long, trees, true); !strings.Contains(got, "git diff aaa bbb") || len(got) > maxDiff+200 {
		t.Fatalf("len %d", len(got))
	}
}

func TestRevalidatePromptOnlyReopened(t *testing.T) {
	p := revalidatePrompt([]Problem{{Blocking: true, Where: "b.txt", What: "deveria ser oi"}}, "", [2]string{}, true)
	if !strings.Contains(p, "- b.txt: deveria ser oi") || strings.Contains(p, "TAREFA") {
		t.Fatalf("%q", p)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/delegate/ -run 'Schemas|GitRules|WorkerPrompt|DiffBlock|Revalidate' -v`
Expected: FAIL, `undefined: workerSchema`

- [ ] **Step 3: Implement** — `internal/delegate/prompts.go`

```go
package delegate

import (
	"fmt"
	"strings"
)

// Problem is one finding of the validator (or of csm's own path check).
type Problem struct {
	Blocking bool   `json:"bloqueante"`
	Where    string `json:"onde"`
	What     string `json:"oque"`
}

type workerOut struct {
	Done    bool     `json:"feito"`
	Summary string   `json:"resumo"`
	Doubts  []string `json:"duvidas"`
}

type verdict struct {
	Approved bool      `json:"aprovado"`
	Problems []Problem `json:"problemas"`
}

const workerSchema = `{"type":"object","properties":{"feito":{"type":"boolean"},"resumo":{"type":"string"},"duvidas":{"type":"array","items":{"type":"string"}}},"required":["feito","resumo","duvidas"]}`

const validatorSchema = `{"type":"object","properties":{"aprovado":{"type":"boolean"},"problemas":{"type":"array","items":{"type":"object","properties":{"bloqueante":{"type":"boolean"},"onde":{"type":"string"},"oque":{"type":"string"}},"required":["bloqueante","onde","oque"]}}},"required":["aprovado","problemas"]}`

// gitRules keep workers off what other sessions rely on: index, branches,
// stash. Rules match the command text Claude writes (code.claude.com/docs/
// en/permissions), so they are a guard rail; the prompt says the same.
var gitRules = func() []string {
	var out []string
	for _, c := range []string{"stash", "checkout", "switch", "reset", "restore", "clean", "rebase", "merge", "add", "commit"} {
		out = append(out, "Bash(git "+c+")", "Bash(git "+c+" *)")
	}
	return out
}()

var readOnlyTools = []string{"Edit", "Write", "NotebookEdit"}

// maxDiff bounds the diff sent to the validator.
const maxDiff = 60000

func workerPrompt(task string, paths []string) string {
	scope := "Mexa só no que a tarefa precisa."
	if len(paths) > 0 {
		scope = "Mexa só em: " + strings.Join(paths, ", ") + "."
	}
	return "Você é um executor delegado pelo csm. Faça só a tarefa abaixo, nesta pasta, e pare.\n\n" +
		"Regras:\n" +
		"- " + scope + "\n" +
		"- Não rode git que muda estado (stash, checkout, switch, reset, restore, clean, rebase, merge, add, commit). Quem commita é outra sessão.\n" +
		"- Leia só o que a tarefa aponta; use grep e trechos, não arquivos inteiros.\n" +
		"- Nunca mostre segredos (.env, tokens, senhas).\n" +
		"- Rode o teste que a tarefa pedir antes de terminar.\n" +
		"- Não chame csm delegar.\n\n" +
		"No fim, responda no formato pedido: feito, resumo (até 5 linhas) e duvidas.\n\n" +
		"TAREFA:\n" + task
}

func fixPrompt(problems []Problem) string {
	return "O validador reprovou. Corrija só isto, sem mudar o resto, e responda no mesmo formato:\n" + listProblems(problems)
}

func validatorPrompt(task, summary, diff string, trees [2]string, git bool) string {
	return "Você valida uma tarefa feita por outra sessão. Não edite nada.\n" +
		"Confira se as mudanças cumprem a tarefa e o critério de pronto. Rode os testes que a tarefa citar.\n" +
		"Bloqueante é só o que impede a tarefa de estar pronta: erro, critério não cumprido, teste falhando. Estilo e sugestões são menores.\n" +
		"Responda no formato pedido.\n\n" +
		"TAREFA:\n" + task + "\n\nRESUMO DO EXECUTOR:\n" + summary + "\n\n" + diffBlock(diff, trees, git)
}

// revalidatePrompt checks only the reopened problems, not the whole task again.
func revalidatePrompt(reopened []Problem, diff string, trees [2]string, git bool) string {
	return "Você valida a correção feita por outra sessão. Não edite nada.\n" +
		"Confira só se estes problemas foram resolvidos e se a correção não quebrou o que eles tocam:\n" +
		listProblems(reopened) + "\nResponda no formato pedido.\n\n" + diffBlock(diff, trees, git)
}

func diffBlock(diff string, trees [2]string, git bool) string {
	switch {
	case !git:
		return "Sem diff (pasta sem git): inspecione os arquivos citados na tarefa."
	case diff == "":
		return "DIFF: vazio (nada mudou)."
	case len(diff) > maxDiff:
		diff = diff[:maxDiff] + fmt.Sprintf("\n…(cortado; o diff completo sai de: git diff %s %s)", trees[0], trees[1])
	}
	return "DIFF:\n" + diff
}

func listProblems(ps []Problem) string {
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "- %s: %s\n", p.Where, p.What)
	}
	return b.String()
}

func blocking(ps []Problem) []Problem {
	var out []Problem
	for _, p := range ps {
		if p.Blocking {
			out = append(out, p)
		}
	}
	return out
}
```

- [ ] **Step 4: Run to verify pass** (same command as Step 2)

Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/delegate/prompts.go internal/delegate/prompts_test.go
git commit -m "feat(delegate): worker/validator prompts, schemas and git rules"
```

### Task B8: Caller for `claude -p`

**Files:**
- Create: `internal/delegate/claude.go`, `internal/delegate/claude_test.go`

- [ ] **Step 1: Write the failing tests** — `internal/delegate/claude_test.go`

```go
package delegate

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCallParsesStructuredOutputAndOrdersArgs(t *testing.T) {
	f := newFixture(t)
	f.reply(1, workerOK)
	c := caller{Bin: f.bin, Dir: f.repo, MarkerDir: f.r.P.LimitDir(), Env: f.r.Env}
	res, err := c.call("conta2", "faça", []string{"--session-id", "abc"}, []string{"Edit"})
	if err != nil || res.Limited {
		t.Fatalf("%+v %v", res, err)
	}
	var w workerOut
	if err := json.Unmarshal(res.Data, &w); err != nil || w.Summary != "criei b.txt" {
		t.Fatalf("%+v %v", w, err)
	}
	if res.Usage.Input != 100 || res.Usage.CacheWrite != 7 || res.CostUSD != 0.01 {
		t.Fatalf("%+v", res)
	}
	call := f.calls()[0]
	if !strings.HasPrefix(call, f.acct("conta2")+"|-p faça --session-id abc --output-format json --settings ") ||
		!strings.HasSuffix(call, "--disallowedTools Edit") {
		t.Fatalf("%q", call)
	}
}

func TestCallReportsLimit(t *testing.T) {
	f := newFixture(t)
	f.limit(1)
	c := caller{Bin: f.bin, Dir: f.repo, MarkerDir: f.r.P.LimitDir(), Env: f.r.Env}
	if res, err := c.call("principal", "faça", nil, nil); err != nil || !res.Limited {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestStructuredFallsBackToResultText(t *testing.T) {
	r := cliResult{Result: "```json\n{\"aprovado\":true,\"problemas\":[]}\n```"}
	if got := string(structured(r)); got != `{"aprovado":true,"problemas":[]}` {
		t.Fatalf("%q", got)
	}
	if structured(cliResult{Result: "não sei"}) != nil {
		t.Fatal("prose is not structured output")
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/delegate/ -run 'Call|Structured' -v`
Expected: FAIL, `undefined: caller`

- [ ] **Step 3: Implement** — `internal/delegate/claude.go`

```go
package delegate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"claude-subscription-manager/internal/runner"
	"claude-subscription-manager/internal/session"
)

// Usage is the token count of one claude -p call.
type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
}

// cliResult is the part of `claude -p --output-format json` csm reads.
// With --json-schema the answer is in structured_output, which is absent
// when the model gave none (code.claude.com/docs/en/headless).
type cliResult struct {
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	CostUSD    float64         `json:"total_cost_usd"`
	Structured json.RawMessage `json:"structured_output"`
	Usage      struct {
		Input      int `json:"input_tokens"`
		Output     int `json:"output_tokens"`
		CacheRead  int `json:"cache_read_input_tokens"`
		CacheWrite int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

type callResult struct {
	Data    json.RawMessage // structured output; nil when the model gave none
	Text    string          // end of the raw output, for error reports
	CostUSD float64
	Usage   Usage
	Limited bool
	Seconds float64
}

// caller runs claude -p on an account inside the project folder.
type caller struct {
	Bin       string
	Dir       string
	MarkerDir string
	Env       func(account string) []string
}

// call runs one headless turn. The prompt goes right after -p and the
// variadic --disallowedTools last, so neither swallows the other. The limit
// hook csm run uses tells a turn that ended on the limit.
func (c caller) call(account, prompt string, flags, disallowed []string) (callResult, error) {
	if err := os.MkdirAll(c.MarkerDir, 0o700); err != nil {
		return callResult{}, err
	}
	marker := filepath.Join(c.MarkerDir, session.NewID()+".json")
	defer os.Remove(marker)
	settings, err := runner.HookSettings(marker)
	if err != nil {
		return callResult{}, err
	}
	args := append([]string{"-p", prompt}, flags...)
	args = append(args, "--output-format", "json", "--settings", settings)
	if len(disallowed) > 0 {
		args = append(append(args, "--disallowedTools"), disallowed...)
	}
	cmd := exec.Command(c.Bin, args...)
	cmd.Dir, cmd.Env = c.Dir, c.Env(account)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	runErr := cmd.Run()
	res := callResult{Seconds: time.Since(start).Seconds(), Text: lastLines(out.String(), 20), Limited: runner.LimitHit(marker)}
	var r cliResult
	if !decodeLast(out.Bytes(), &r) {
		switch {
		case res.Limited:
			return res, nil
		case runErr != nil:
			return res, fmt.Errorf("claude falhou (%v): %s", runErr, res.Text)
		}
		return res, fmt.Errorf("saída do claude ilegível: %s", res.Text)
	}
	res.CostUSD = r.CostUSD
	res.Usage = Usage{Input: r.Usage.Input, Output: r.Usage.Output, CacheRead: r.Usage.CacheRead, CacheWrite: r.Usage.CacheWrite}
	res.Data = structured(r)
	return res, nil
}

// decodeLast parses the last output line that is a JSON object.
func decodeLast(b []byte, v any) bool {
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), v) == nil {
			return true
		}
	}
	return false
}

// structured is the schema answer, falling back to a JSON block in the text.
func structured(r cliResult) json.RawMessage {
	if len(r.Structured) > 0 && string(r.Structured) != "null" {
		return r.Structured
	}
	s := strings.TrimSpace(r.Result)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
	if strings.HasPrefix(s, "{") && json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	return nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
```

- [ ] **Step 4: Run to verify pass** (same command as Step 2)

Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/delegate/claude.go internal/delegate/claude_test.go
git commit -m "feat(delegate): claude -p caller with limit detection"
```

### Task B9: Stats

**Files:**
- Create: `internal/delegate/stats.go`, `internal/delegate/stats_test.go`

- [ ] **Step 1: Write the failing test** — `internal/delegate/stats_test.go`

```go
package delegate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatsAppendReadSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "stats.jsonl")
	for _, s := range []Stat{
		{At: testNow, Task: "t1", Account: "principal", Role: "executor", ContextMode: true, CostUSD: 0.02, Usage: Usage{Input: 100}},
		{At: testNow, Task: "t1", Account: "conta2", Role: "validador", ContextMode: true, CostUSD: 0.01, Usage: Usage{Input: 50}},
		{At: testNow, Task: "t2", Account: "principal", Role: "executor", ContextMode: false, CostUSD: 0.05, Usage: Usage{Input: 400}},
	} {
		if err := AppendStat(path, s); err != nil {
			t.Fatal(err)
		}
	}
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0); err == nil {
		f.WriteString("quebrada\n")
		f.Close()
	}
	stats := ReadStats(path)
	if len(stats) != 3 {
		t.Fatalf("%d stats", len(stats))
	}
	sum := StatsSummary(stats)
	row := func(prefix string) []string {
		for _, l := range strings.Split(sum, "\n") {
			if strings.HasPrefix(l, prefix) {
				return strings.Fields(strings.TrimPrefix(l, prefix))
			}
		}
		t.Fatalf("no row %q in\n%s", prefix, sum)
		return nil
	}
	if r := row("com context-mode"); r[0] != "1" || r[1] != "150" || r[5] != "$0.03" {
		t.Fatalf("com: %q", r)
	}
	if r := row("sem context-mode"); r[0] != "1" || r[1] != "400" {
		t.Fatalf("sem: %q", r)
	}
	if r := row("principal"); r[0] != "2" || r[1] != "500" {
		t.Fatalf("principal: %q", r)
	}
	if StatsSummary(nil) != "Sem delegações registradas ainda.\n" {
		t.Fatal("empty summary")
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/delegate/ -run Stats -v`
Expected: FAIL, `undefined: Stat`

- [ ] **Step 3: Implement** — `internal/delegate/stats.go`

```go
package delegate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// Stat is one claude call of a delegation. It never holds the task text.
type Stat struct {
	At          time.Time `json:"at"`
	Task        string    `json:"task"`
	Account     string    `json:"account"`
	Role        string    `json:"role"`
	Round       int       `json:"round"`
	ContextMode bool      `json:"contextMode"`
	Seconds     float64   `json:"seconds"`
	CostUSD     float64   `json:"costUsd"`
	Usage       Usage     `json:"usage"`
}

func AppendStat(path string, s Stat) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// ReadStats reads every valid line; a missing file or broken line is skipped.
func ReadStats(path string) []Stat {
	b, _ := os.ReadFile(path)
	var out []Stat
	for _, l := range strings.Split(string(b), "\n") {
		var s Stat
		if json.Unmarshal([]byte(l), &s) == nil && s.Task != "" {
			out = append(out, s)
		}
	}
	return out
}

type agg struct {
	tasks map[string]bool
	calls int
	cost  float64
	u     Usage
}

func (a *agg) add(s Stat) {
	if a.tasks == nil {
		a.tasks = map[string]bool{}
	}
	a.tasks[s.Task] = true
	a.calls++
	a.cost += s.CostUSD
	a.u.Input += s.Usage.Input
	a.u.Output += s.Usage.Output
	a.u.CacheRead += s.Usage.CacheRead
	a.u.CacheWrite += s.Usage.CacheWrite
}

// StatsSummary averages tokens and cost per delegation, with and without
// context-mode, then totals per account.
func StatsSummary(stats []Stat) string {
	if len(stats) == 0 {
		return "Sem delegações registradas ainda.\n"
	}
	byCM := map[bool]*agg{}
	byAccount := map[string]*agg{}
	for _, s := range stats {
		if byCM[s.ContextMode] == nil {
			byCM[s.ContextMode] = &agg{}
		}
		if byAccount[s.Account] == nil {
			byAccount[s.Account] = &agg{}
		}
		byCM[s.ContextMode].add(s)
		byAccount[s.Account].add(s)
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MÉDIA POR DELEGAÇÃO\tDELEGAÇÕES\tENTRADA\tSAÍDA\tCACHE LIDO\tCACHE ESCRITO\tCUSTO")
	for _, cm := range []bool{true, false} {
		a := byCM[cm]
		if a == nil {
			continue
		}
		label := "sem context-mode"
		if cm {
			label = "com context-mode"
		}
		n := len(a.tasks)
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t$%.2f\n", label, n,
			a.u.Input/n, a.u.Output/n, a.u.CacheRead/n, a.u.CacheWrite/n, a.cost/float64(n))
	}
	fmt.Fprintln(tw, "\t\t\t\t\t\t")
	fmt.Fprintln(tw, "POR CONTA\tCHAMADAS\tENTRADA\tSAÍDA\tCACHE LIDO\tCACHE ESCRITO\tCUSTO")
	names := make([]string, 0, len(byAccount))
	for n := range byAccount {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		a := byAccount[n]
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t$%.2f\n", n, a.calls, a.u.Input, a.u.Output, a.u.CacheRead, a.u.CacheWrite, a.cost)
	}
	tw.Flush()
	return b.String()
}
```

- [ ] **Step 4: Run to verify pass** (same command as Step 2)

Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/delegate/stats.go internal/delegate/stats_test.go
git commit -m "feat(delegate): per-call stats and summary"
```

### Task B10: The delegation flow (`Run`)

**Files:**
- Modify: `internal/delegate/delegate.go` (replace the types-only file with the full one below, which keeps `Options` and `Deps` unchanged)
- Create: `internal/delegate/delegate_test.go`

- [ ] **Step 1: Write the failing tests** — `internal/delegate/delegate_test.go`

```go
package delegate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var sessionArg = regexp.MustCompile(`--session-id ([0-9a-f-]{36})`)

func TestRunApprovedKeepsUserGitStateIntact(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.repo, "a.txt"), "a mudado\n", 0o644)
	f.git("add", "a.txt")
	mustWrite(t, filepath.Join(f.repo, "c.txt"), "rascunho\n", 0o644)
	staged := f.git("diff", "--cached", "--name-only")
	f.script(1, `test -f c.txt && echo oi > b.txt`) // the worker sees the user's draft
	f.reply(1, workerOK)
	f.reply(2, approve)

	rep := Run(f.deps(), "principal", "crie b.txt", Options{Rounds: 2, ValidatorModel: "sonnet"})
	if rep.Status != Approved || rep.ExitCode != 0 {
		t.Fatalf("%+v", rep)
	}
	if !strings.Contains(rep.DiffStat, "b.txt") || strings.Contains(rep.DiffStat, "a.txt") || strings.Contains(rep.DiffStat, "c.txt") {
		t.Fatalf("stat %q", rep.DiffStat)
	}
	if rep.Worker != "principal" || rep.Validator != "conta2" || rep.Summary != "criei b.txt" {
		t.Fatalf("%+v", rep)
	}
	if got := f.git("diff", "--cached", "--name-only"); got != staged {
		t.Fatalf("index changed: %q", got)
	}
	calls := f.calls()
	if len(calls) != 2 {
		t.Fatalf("calls %q", calls)
	}
	if !strings.Contains(calls[0], "--permission-mode acceptEdits") || !strings.Contains(calls[0], "Bash(git stash *)") || strings.Contains(calls[0], "Edit Write") {
		t.Fatalf("worker args %q", calls[0])
	}
	if !strings.Contains(calls[1], "--disallowedTools Edit Write NotebookEdit Bash(git stash)") || !strings.Contains(calls[1], "--model sonnet") || strings.Contains(calls[1], "acceptEdits") {
		t.Fatalf("validator args %q", calls[1])
	}
}

func TestRunRetriesOnWorkerAccount(t *testing.T) {
	f := newFixture(t)
	f.script(1, `echo errado > b.txt`)
	f.reply(1, workerOK)
	f.reply(2, `{"aprovado":false,"problemas":[{"bloqueante":true,"onde":"b.txt","oque":"deveria ser oi"},{"bloqueante":false,"onde":"b.txt","oque":"falta acento"}]}`)
	f.script(3, `echo oi > b.txt`)
	f.reply(3, workerOK)
	f.reply(4, approve)

	rep := Run(f.deps(), "principal", "crie b.txt com oi", Options{Rounds: 2})
	if rep.Status != Approved || rep.Rounds != 2 {
		t.Fatalf("%+v", rep)
	}
	calls := f.calls()
	id := sessionArg.FindStringSubmatch(calls[0])[1]
	if !strings.HasPrefix(calls[2], "primary|") || !strings.Contains(calls[2], "--resume "+id) ||
		!strings.Contains(calls[2], "deveria ser oi") || strings.Contains(calls[2], "falta acento") {
		t.Fatalf("fix call %q", calls[2])
	}
	if !strings.Contains(calls[3], "deveria ser oi") || strings.Contains(calls[3], "TAREFA") {
		t.Fatalf("revalidation %q", calls[3])
	}
}

func TestRunRejectsAfterRounds(t *testing.T) {
	f := newFixture(t)
	f.reply(1, workerOK)
	f.reply(2, `{"aprovado":false,"problemas":[]}`) // rejected without naming a problem
	rep := Run(f.deps(), "principal", "x", Options{Rounds: 0})
	if rep.Status != Rejected || rep.ExitCode != 1 || len(rep.Problems) != 1 || !rep.Problems[0].Blocking {
		t.Fatalf("%+v", rep)
	}
}

func TestRunMovesWorkerOnLimit(t *testing.T) {
	f := newFixture(t)
	f.limit(1)
	f.reply(2, workerOK)
	f.reply(3, approve)
	rep := Run(f.deps(), "principal", "x", Options{Rounds: 2})
	if rep.Status != Approved || rep.Worker != "conta2" || rep.Validator != "conta2" {
		t.Fatalf("%+v", rep)
	}
	calls := f.calls()
	id := sessionArg.FindStringSubmatch(calls[0])[1]
	if !strings.HasPrefix(calls[1], f.acct("conta2")+"|-p continue ") || !strings.Contains(calls[1], "--resume "+id) {
		t.Fatalf("resume %q", calls[1])
	}
}

func TestRunRotationOffOriginStaysOnIt(t *testing.T) {
	f := newFixture(t)
	if err := f.r.Reg.SetRotation("conta2", false); err != nil {
		t.Fatal(err)
	}
	f.reply(1, workerOK)
	f.reply(2, approve)
	rep := Run(f.deps(), "conta2", "x", Options{Rounds: 2})
	if rep.Status != Approved || rep.Worker != "conta2" || rep.Validator != "conta2" {
		t.Fatalf("%+v", rep)
	}
	for _, c := range f.calls() {
		if !strings.HasPrefix(c, f.acct("conta2")+"|") {
			t.Fatalf("left the account: %q", c)
		}
	}
	if !strings.Contains(strings.Join(rep.Notes, " "), "sem rodízio") {
		t.Fatalf("notes %q", rep.Notes)
	}
}

func TestRunSkipsAccountAboveBrake(t *testing.T) {
	f := newFixture(t)
	f.usage("principal", 90, 0, 144*time.Hour) // above the 85% brake, below 95%
	f.reply(1, workerOK)
	f.reply(2, approve)
	rep := Run(f.deps(), "principal", "x", Options{Rounds: 2})
	if rep.Worker != "conta2" || rep.Validator != "principal" {
		t.Fatalf("%+v", rep)
	}
}

func TestRunFlagsChangesOutsidePaths(t *testing.T) {
	f := newFixture(t)
	f.script(1, `mkdir -p src lib && echo x > src/ok.txt && echo y > fora.txt && echo z > lib/outra.txt`)
	f.reply(1, workerOK)
	f.reply(2, approve)
	d := f.deps()
	d.Others = func() []string { return []string{"lib"} } // another delegation owns lib
	rep := Run(d, "principal", "x", Options{Paths: []string{"src"}, Rounds: 0})
	if rep.Status != Rejected || len(rep.Problems) != 1 || rep.Problems[0].Where != "fora.txt" {
		t.Fatalf("%+v", rep)
	}
	if !strings.Contains(rep.DiffStat, "src/ok.txt") || strings.Contains(rep.DiffStat, "fora.txt") {
		t.Fatalf("stat %q", rep.DiffStat)
	}
}

func TestRunSkipsAccountsWithoutContextMode(t *testing.T) {
	f := newFixture(t)
	f.reply(1, workerOK)
	f.reply(2, approve)
	rep := Run(f.deps(), "principal", "x", Options{Rounds: 2, Skip: []string{"principal"}})
	if rep.Worker != "conta2" || !strings.Contains(strings.Join(rep.Notes, " "), "csm sync") {
		t.Fatalf("%+v", rep)
	}
}

func TestRunNoAccount(t *testing.T) {
	f := newFixture(t)
	f.usage("principal", 99, 0, 144*time.Hour)
	f.usage("conta2", 99, 0, 144*time.Hour)
	rep := Run(f.deps(), "principal", "x", Options{Rounds: 2})
	if rep.Status != Failed || rep.ExitCode != 3 || len(f.calls()) != 0 {
		t.Fatalf("%+v %q", rep, f.calls())
	}
}

func TestRunWithoutValidation(t *testing.T) {
	f := newFixture(t)
	f.reply(1, workerOK)
	rep := Run(f.deps(), "principal", "x", Options{NoValidate: true})
	if rep.Status != DoneNoCheck || rep.ExitCode != 0 || len(f.calls()) != 1 {
		t.Fatalf("%+v", rep)
	}
}

func TestRunOutsideGit(t *testing.T) {
	f := newFixture(t)
	f.r.Cwd = t.TempDir()
	f.reply(1, workerOK)
	f.reply(2, approve)
	rep := Run(f.deps(), "principal", "x", Options{Rounds: 2})
	if rep.Status != Approved || !strings.Contains(strings.Join(rep.Notes, " "), "sem git") || !strings.Contains(f.calls()[1], "Sem diff") {
		t.Fatalf("%+v", rep)
	}
}

func TestRunRecordsStatsWithoutTaskText(t *testing.T) {
	f := newFixture(t)
	f.reply(1, workerOK)
	f.reply(2, approve)
	d := f.deps()
	Run(d, "principal", "tarefa secreta", Options{Rounds: 2, ContextMode: true})
	stats := ReadStats(d.Stats)
	if len(stats) != 2 || stats[0].Role != "executor" || stats[1].Role != "validador" || !stats[0].ContextMode || stats[0].Task != "t1" {
		t.Fatalf("%+v", stats)
	}
	if b, _ := os.ReadFile(d.Stats); strings.Contains(string(b), "secreta") {
		t.Fatal("task text in stats")
	}
}

func TestReportString(t *testing.T) {
	r := Report{Status: Rejected, Worker: "conta2", Validator: "principal", Rounds: 2, Summary: "fiz",
		DiffStat: " b.txt | 1 +", Problems: []Problem{{Blocking: true, Where: "b.txt", What: "errado"}, {Where: "c", What: "estilo"}},
		Doubts: []string{"qual porta?"}, Notes: []string{"n1"}}
	want := "csm delegar: REPROVADO\nexecutor: conta2  validador: principal  rodadas: 2\nresumo: fiz\narquivos:\n b.txt | 1 +\n" +
		"problemas:\n- [bloqueante] b.txt: errado\n- [menor] c: estilo\ndúvidas do executor:\n- qual porta?\nnota: n1\n"
	if got := r.String(); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
```

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./internal/delegate/ -v`
Expected: FAIL, `undefined: Run`

- [ ] **Step 3: Implement** — `internal/delegate/delegate.go`

```go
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
	Skip           []string `json:"skip,omitempty"` // accounts without context-mode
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
			if !v.Approved && len(blocking(v.Problems)) == 0 {
				v.Problems = append(v.Problems, Problem{Blocking: true, Where: "-", What: "o validador reprovou sem apontar o problema"})
			}
			problems = append(problems, v.Problems...)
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
		res, err := j.c.call(account, prompt, flags, gitRules)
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
		if j.o.DSP {
			flags = append(flags, "--dangerously-skip-permissions")
		}
		fmt.Fprintf(j.d.Log, "csm: validador em %s.\n", v)
		res, err := j.c.call(v, prompt, flags, append(slices.Clone(readOnlyTools), gitRules...))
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

func (j *job) record(account, role string, round int, res callResult) {
	if j.d.Stats == "" {
		return
	}
	_ = AppendStat(j.d.Stats, Stat{At: j.d.R.Now(), Task: j.d.TaskID, Account: account, Role: role, Round: round,
		ContextMode: j.o.ContextMode, Seconds: res.Seconds, CostUSD: res.CostUSD, Usage: res.Usage})
}
```

- [ ] **Step 4: Run all delegate tests**

Run: `./scripts/go test ./internal/delegate/ -v -race`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/delegate/
git commit -m "feat(delegate): worker/validator flow with retries and limit moves"
```

### Task B11: Runner — env, orchestrator prompt, pending runs on resume, exit warning

**Files:**
- Create: `internal/runner/orchestrator.go`
- Modify: `internal/runner/runner.go`, `internal/runner/limit.go`, `internal/runner/runner_test.go`

- [ ] **Step 1: Update the fake Claude in `runner_test.go`** so existing log assertions ignore the new flag. Replace this line of `fakeClaude`:

```sh
  if [ "$a" = "--settings" ]; then prev="$a"; continue; fi
```

with:

```sh
  if [ "$prev" = "--append-system-prompt" ]; then printf '%s' "$a" > "$CSM_TEST_LOG.asp"; prev=""; continue; fi
  if [ "$a" = "--settings" ] || [ "$a" = "--append-system-prompt" ]; then prev="$a"; continue; fi
```

- [ ] **Step 2: Write the failing tests** (append to `runner_test.go`; add `"claude-subscription-manager/internal/runs"` to its imports)

```go
func TestEnvExportsProfileAndSession(t *testing.T) {
	r, _ := newTestRunner(t)
	t.Setenv("CSM_PROFILE", "velho")
	t.Setenv("CSM_SESSION", "velha")
	r.Session = "abc"
	var prof, sess []string
	for _, kv := range r.Env("conta2") {
		if strings.HasPrefix(kv, "CSM_PROFILE=") {
			prof = append(prof, kv)
		}
		if strings.HasPrefix(kv, "CSM_SESSION=") {
			sess = append(sess, kv)
		}
	}
	if !reflect.DeepEqual(prof, []string{"CSM_PROFILE=conta2"}) || !reflect.DeepEqual(sess, []string{"CSM_SESSION=abc"}) {
		t.Fatalf("%q %q", prof, sess)
	}
	r.Session = ""
	for _, kv := range r.Env("principal") {
		if strings.HasPrefix(kv, "CSM_SESSION=") {
			t.Fatalf("stale session %q", kv)
		}
	}
}

func TestLaunchOffersDelegationWhenItDrives(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(log + ".asp"); err != nil || !strings.Contains(string(b), "csm delegar") {
		t.Fatalf("%q %v", b, err)
	}
}

func TestLaunchKeepsUserSystemPrompt(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	if _, err := r.Auto([]string{"--append-system-prompt", "meu"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(log + ".asp"); string(b) != "meu" {
		t.Fatalf("%q", b)
	}
}

func TestLaunchSkipsDelegationPromptWithOneAccount(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	if err := r.Reg.SetRotation("conta2", false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log + ".asp"); err == nil {
		t.Fatal("prompt added with a single account")
	}
}

func TestLimitSwitchListsPendingDelegations(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	t.Setenv("CSM_TEST_LIMIT_ON", "primary")
	sid := "33333333-3333-4333-8333-333333333333"
	proj := os.Getenv("CSM_TEST_PROJ")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(proj, sid+".jsonl"), "x")
	st := runs.Store{Dir: r.P.RunsDir()}
	for _, m := range []runs.Meta{
		{ID: "d1", Session: sid, State: runs.Done, StartedAt: now},
		{ID: "d2", Session: sid, State: runs.Running, PID: os.Getpid(), StartedAt: now.Add(time.Minute)},
		{ID: "d3", Session: "outra", State: runs.Done, StartedAt: now},
	} {
		if err := st.Create(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Auto([]string{"--resume", sid}); err != nil {
		t.Fatal(err)
	}
	got := readLog(t, log)
	want := r.P.ProfileDir("conta2") + " --resume " + sid + " continue. Delegações desta sessão: d1 pronta → csm delegar --relatorio d1; d2 rodando → csm delegar --aguardar d2 (em background)."
	if len(got) != 2 || got[1] != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestNormalExitWarnsAboutRunningDelegations(t *testing.T) {
	r, _ := newTestRunner(t)
	var out bytes.Buffer
	r.Out = &out
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	st := runs.Store{Dir: r.P.RunsDir()}
	if err := st.Create(runs.Meta{ID: "d1", Cwd: r.Cwd, State: runs.Running, PID: os.Getpid(), StartedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1 delegação(ões) ainda rodando (csm delegar --lista)") {
		t.Fatalf("%q", out.String())
	}
}
```

- [ ] **Step 3: Run to verify failure**

Run: `./scripts/go test ./internal/runner/ -v`
Expected: FAIL, `r.Session undefined`

- [ ] **Step 4: Implement**

Create `internal/runner/orchestrator.go`:

```go
package runner

import (
	"fmt"
	"slices"
	"strings"

	"claude-subscription-manager/internal/runs"
)

// orchestratorPrompt tells the session csm drives how to hand work to other
// accounts. Short on purpose: it rides on every request (cached).
const orchestratorPrompt = `csm: há outras contas Claude disponíveis. Para tarefas autocontidas, rode "csm delegar" via Bash: um executor noutra conta faz a tarefa nesta pasta e outra conta valida; você recebe um relatório curto.
- Brief: o que fazer, arquivo:linha exatos, critério de pronto e o teste a rodar. Nunca "leia tudo para entender".
- Use --pastas a/,b/ com as pastas que a tarefa pode mexer; tarefas com pastas diferentes rodam em paralelo.
- O que cabe em ~10 chamadas de ferramenta, faça você mesmo: delegar tem custo fixo.
- Divida por fatia vertical (módulo inteiro), não por camada.
- Se for demorar, rode em background (run_in_background). Leia o relatório; não refaça o trabalho.
- Ao retomar, se o csm disser que há delegações pendentes, busque os relatórios antes de continuar.
- Nunca use --sem-context-mode, a não ser que o usuário peça.
- O csm não commita: commitar é com você ou com o usuário.`

// hasSystemPrompt reports a user system prompt flag, which csm leaves alone.
func hasSystemPrompt(args []string) bool {
	flags := []string{"--system-prompt", "--system-prompt-file", "--append-system-prompt", "--append-system-prompt-file"}
	return slices.ContainsFunc(args, func(a string) bool {
		return slices.ContainsFunc(flags, func(f string) bool { return a == f || strings.HasPrefix(a, f+"=") })
	})
}

// offersDelegation: csm drives the session, the account rotates (its context
// may go to others) and there is another account to delegate to.
func (r Runner) offersDelegation(name string, args []string) bool {
	return !hasSystemPrompt(args) && r.Reg.Rotates(name) && len(r.pool(name)) >= 2
}

func (r Runner) runs() runs.Store { return runs.Store{Dir: r.P.RunsDir()} }

// resumePrompt is what the next account gets after a limit: "continue", plus
// the session's delegations not yet delivered (the last 3), so the
// orchestrator picks up their reports.
func (r Runner) resumePrompt(id string) string {
	st := r.runs()
	pend := st.Pending(id)
	if len(pend) == 0 {
		return limitPrompt
	}
	if len(pend) > 3 {
		pend = pend[len(pend)-3:]
	}
	var parts []string
	for _, m := range pend {
		if st.Ready(m) {
			parts = append(parts, m.ID+" pronta → csm delegar --relatorio "+m.ID)
		} else {
			parts = append(parts, m.ID+" rodando → csm delegar --aguardar "+m.ID+" (em background)")
		}
	}
	return limitPrompt + ". Delegações desta sessão: " + strings.Join(parts, "; ") + "."
}

// warnRunning tells, on the way out, about delegations still working here.
func (r Runner) warnRunning() {
	cwd, err := r.cwd()
	if err != nil {
		return
	}
	if n := len(r.runs().Running(cwd)); n > 0 {
		fmt.Fprintf(r.Out, "csm: %d delegação(ões) ainda rodando (csm delegar --lista).\n", n)
	}
}
```

In `internal/runner/runner.go`:

1. Add to the `Runner` struct, after `Mode`:

```go
	// Session is the conversation csm drives; exported to Claude as CSM_SESSION.
	Session string
```

2. Replace `env` with:

```go
func (r Runner) env(name string) []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") && !strings.HasPrefix(kv, "CSM_PROFILE=") && !strings.HasPrefix(kv, "CSM_SESSION=") {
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
```

3. In `launch`, inside `if onLimit != nil {`, right after `args = append([]string{"--settings", settings}, args...)`, add:

```go
		if r.offersDelegation(name, args) {
			args = append([]string{"--append-system-prompt", orchestratorPrompt}, args...)
		}
```

(`args` starts with `--settings` here; `hasSystemPrompt` still sees the user's own flags after it.)

4. In `drive`, add as the first line of the function body:

```go
	defer r.warnRunning()
```

and as the first line inside `for {`:

```go
		r.Session = id
```

5. Replace both `continueArgs(projDir, id, plan.Rest)` calls in `drive` with `continueArgs(projDir, id, plan.Rest, r.resumePrompt(id))`.

In `internal/runner/limit.go`, replace `continueArgs`:

```go
// continueArgs resumes the session on the next account and sends prompt.
// An unknown session opens the picker, where there is nothing to send it to.
func continueArgs(projDir, id string, rest []string, prompt string) []string {
	args := session.NextArgs(projDir, id, rest)
	if id == "" {
		return args
	}
	return slices.Insert(args, 2, prompt)
}
```

- [ ] **Step 5: Run all runner tests**

Run: `./scripts/go test ./internal/runner/ -v -race`
Expected: PASS (old log assertions still hold: the fake drops `--append-system-prompt`)

- [ ] **Step 6: Commit**

```bash
git add internal/runner/
git commit -m "feat(runner): orchestrator prompt, CSM_PROFILE/CSM_SESSION, pending delegations on resume"
```

### Task B12: CLI — `csm delegar` and doctor

**Files:**
- Create: `cmd/csm/delegar.go`, `cmd/csm/delegar_test.go`
- Modify: `cmd/csm/main.go` (dispatch, usage text, doctor)

- [ ] **Step 1: Write the failing tests** — `cmd/csm/delegar_test.go`

```go
package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/claudejson"
	"claude-subscription-manager/internal/fakeclaude"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/runs"
)

// TestMain lets a test re-run this binary as csm (CSM_TEST_MAIN=1), so
// `csm delegar` can spawn its own detached runner during tests.
func TestMain(m *testing.M) {
	if os.Getenv("CSM_TEST_MAIN") == "1" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func TestParseDelegar(t *testing.T) {
	c, err := parseDelegar([]string{"faça", "--pastas", "a, b/", "--conta", "c2", "--rodadas", "1", "--model", "opus",
		"--model-validador", "haiku", "--dsp", "--sem-validar", "--sem-context-mode"})
	if err != nil {
		t.Fatal(err)
	}
	if c.task != "faça" || !reflect.DeepEqual(c.opts.Paths, []string{"a", "b/"}) || c.opts.Account != "c2" || c.opts.Rounds != 1 ||
		c.opts.Model != "opus" || c.opts.ValidatorModel != "haiku" || !c.opts.DSP || !c.opts.NoValidate || !c.noCM {
		t.Fatalf("%+v", c)
	}
	if c, _ := parseDelegar([]string{"x"}); c.opts.Rounds != 2 || c.opts.ValidatorModel != "sonnet" {
		t.Fatalf("defaults %+v", c.opts)
	}
	if c, err := parseDelegar([]string{"--aguardar", "ab12"}); err != nil || c.action != "aguardar" || c.id != "ab12" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range [][]string{nil, {"a", "b"}, {"--rodadas", "x", "t"}, {"--pastas"}, {"--lista", "t"}, {"t", "-"}, {"--xx", "t"}} {
		if _, err := parseDelegar(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func TestCMLabel(t *testing.T) {
	if cmLabel("plugin", claudejson.CMPresent) != "plugin (todas as contas)" || cmLabel("mcp", claudejson.CMPresent) != "MCP" ||
		cmLabel("", claudejson.CMAbsent) != "ausente" || cmLabel("", claudejson.CMUnknown) != "desconhecido" {
		t.Fatal("labels")
	}
}

// TestDelegarSurvivesParentDeath runs `csm delegar` as a subprocess, kills it
// once the detached runner started, and checks the runner still finishes and
// leaves its report.
func TestDelegarSurvivesParentDeath(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	fake := filepath.Join(home, "fake")
	repo := filepath.Join(home, "repo")
	for _, d := range []string{bin, fake, repo, filepath.Join(home, ".claude")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, s string, perm os.FileMode) {
		if err := os.WriteFile(path, []byte(s), perm); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "claude"), fakeclaude.Script, 0o755)
	write(filepath.Join(fake, "1.sh"), "sleep 1; echo oi > b.txt", 0o600) // slow worker
	write(filepath.Join(fake, "1.json"), fakeclaude.Reply(`{"feito":true,"resumo":"ok","duvidas":[]}`), 0o600)
	usage := `{"cachedUsageUtilization":{"fetchedAtMs":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `,"utilization":{"five_hour":{"utilization":1,"resets_at":"2099-01-01T00:00:00Z"},"seven_day":{"utilization":1,"resets_at":"2099-01-01T00:00:00Z"}}}}`
	write(filepath.Join(home, ".claude.json"), usage, 0o600)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "delegar", "--sem-context-mode", "--sem-validar", "crie b.txt")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "CSM_TEST_MAIN=1", "HOME="+home, "CSM_FAKE_DIR="+fake,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "CSM_PROFILE=", "CSM_SESSION=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(stderr)
	started := false
	for sc.Scan() {
		if strings.Contains(sc.Text(), "iniciada") {
			started = true
			break
		}
	}
	if !started {
		t.Fatal("never started")
	}
	_ = cmd.Process.Kill() // the "Claude closed" moment
	_ = cmd.Wait()

	st := runs.Store{Dir: paths.Paths{Home: home}.RunsDir()}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if l := st.List(); len(l) == 1 && l[0].State == runs.Done {
			text, code := st.Result(l[0])
			if code != 0 || !strings.Contains(text, "FEITO") {
				t.Fatalf("%d %q", code, text)
			}
			if _, err := os.Stat(filepath.Join(repo, "b.txt")); err != nil {
				t.Fatal("worker change missing")
			}
			if _, err := os.Stat(st.TaskPath(l[0].ID)); err == nil {
				t.Fatal("task text left on disk")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("runner never finished: %+v", st.List())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

```

Add `"strconv"` to the imports of that test file. The test home has no git repo in `repo`, so the run notes "pasta sem git" — that's fine here; snapshots are covered in `internal/delegate`.

- [ ] **Step 2: Run to verify failure**

Run: `./scripts/go test ./cmd/csm/ -v`
Expected: FAIL, `undefined: parseDelegar`

- [ ] **Step 3: Implement** — `cmd/csm/delegar.go`

```go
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

const delegarHelp = `uso: csm delegar "<tarefa>" | --arquivo <f> | -   [--pastas a,b] [--conta X] [--rodadas N]
         [--model M] [--model-validador M] [--dsp] [--sem-validar] [--sem-context-mode]
     csm delegar --aguardar <id> | --relatorio <id> | --lista | --cancelar <id> | --stats`

var contextModeInstall = []string{
	"/plugin marketplace add mksglu/claude-context-mode",
	"/plugin install context-mode@claude-context-mode",
}

func installLines(indent string) string { return indent + strings.Join(contextModeInstall, "\n"+indent) }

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
	if m.State == runs.Done || (m.State == runs.Running && !runs.Alive(m.PID)) {
		_ = store.Update(m.ID, func(x *runs.Meta) { x.State = runs.Delivered })
	}
	return code
}

// delegarStart checks what must fail fast, then hands the work to a detached
// runner and waits for its report (the runner goes on if this process dies).
func (a *app) delegarStart(store runs.Store, c delegarCmd) (int, error) {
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
	pid, exited, err := runs.Spawn(exe, []string{"delegar", "--executar", id}, os.Environ(), cwd, store.LogPath(id))
	if err != nil {
		return 1, err
	}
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
	claims := delegate.ClaimsFor(a.p.DelegarDir(), m.Cwd)
	pid := os.Getpid()
	release, err := claims.Take(pid, opts.Paths, func(p string) {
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
		Others: func() []string { return claims.Others(pid) }}, m.Origin, string(task), opts)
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
```

In `cmd/csm/main.go`:

1. Dispatch, after the `"modo"` case:

```go
	case "delegar":
		code, err = a.delegar(rest)
```

2. `usageText`, after the `csm modo` lines:

```
  csm delegar "<tarefa>" [--pastas a,b] ...
                              roda a tarefa noutra conta e valida em outra
                              (csm delegar --lista | --aguardar | --stats)
```

3. In `doctor`, before `if problems > 0 {`:

```go
	cwd, _ := os.Getwd()
	missing := false
	for _, n := range a.reg.All() {
		how, st := claudejson.ContextMode(a.p.PrimaryDir(), a.p.ConfigJSON(n, a.reg.IsPrimary(n)), cwd)
		report(st != claudejson.CMAbsent, n+": context-mode "+cmLabel(how, st))
		missing = missing || st == claudejson.CMAbsent
	}
	if missing {
		fmt.Fprintf(a.out, "       o csm delegar precisa do context-mode. Instale uma vez na conta principal (vale para todas):\n%s\n       Instalou como MCP? Rode csm sync para copiar para as outras contas.\n", installLines("         "))
	}
```

- [ ] **Step 4: Run to verify pass**

Run: `./scripts/go test ./cmd/csm/ -v -race && ./scripts/go vet ./...`
Expected: PASS, no vet output

- [ ] **Step 5: Commit**

```bash
git add cmd/csm/
git commit -m "feat(cli): csm delegar with detached runs, and context-mode in doctor"
```

### Task B13: README, full check, end-to-end with the real Claude

**Files:**
- Modify: `README.md`

- [ ] **Step 1: Add to the "Uso" block**

```
csm delegar "corrija o teste X em src/a.go:40; rode go test ./src/" --pastas src
csm delegar --lista   # delegações desta pasta (--aguardar <id>, --relatorio <id>, --cancelar <id>)
csm delegar --stats   # tokens e custo por delegação, com e sem context-mode
```

- [ ] **Step 2: Add sections after "### Modo balancear"**

```markdown
### Delegar tarefas

Dentro de uma sessão aberta pelo `csm run`, o Claude sabe que pode rodar
`csm delegar`: um executor noutra conta (a de maior urgência, com folga na
janela de 5h) faz uma tarefa fechada nesta pasta, e outra conta valida, só
lendo. A conversa principal recebe um relatório curto e nunca é relida noutra
conta.

- **Brief curto:** o que fazer, `arquivo:linha`, critério de pronto e o teste a
  rodar. O executor começa do zero, sem o contexto da conversa.
- **`--pastas a,b`:** o que a tarefa pode mexer. Tarefas com pastas diferentes
  rodam em paralelo; quem pede uma pasta ocupada espera. Mudança fora delas é
  reprovada pelo próprio `csm`, sem gastar modelo (inclui mudança sua feita
  durante a delegação).
- **Validação:** reprovou, volta para o mesmo executor, na mesma conta (o
  cache dele ainda vale), até `--rodadas` (padrão 2). O validador usa
  `--model-validador` (padrão `sonnet`).
- **Git protegido:** executor e validador não podem rodar `stash`, `checkout`,
  `reset`, `add`, `commit` e parecidos. A foto antes/depois usa um índice
  temporário: seu índice, branch e stash ficam como estavam. O `csm` nunca
  commita.
- **Conta sem rodízio:** a delegação roda só nela; o contexto não sai.
- **Sobrevive à troca de conta:** a delegação roda num processo separado. Se a
  conta da conversa bater o limite, o `csm` troca de conta e avisa a conversa
  das delegações pendentes. Relatórios ficam em
  `~/.claude-profiles/.delegar/runs/` por 7 dias depois de entregues.

### context-mode (obrigatório no delegar)

O [context-mode](https://glama.ai/mcp/servers/mksglu/claude-context-mode)
guarda saídas grandes de ferramentas (testes, logs, builds) fora do contexto.
Sem ele os executores ficam caros, então o `csm delegar` recusa rodar sem ele.
Instale uma vez na conta principal (os plugins são compartilhados entre as
contas):

    /plugin marketplace add mksglu/claude-context-mode
    /plugin install context-mode@claude-context-mode

`csm doctor` mostra se cada conta tem. Para rodar sem: `--sem-context-mode`,
ou `"requireContextMode": false` no `csm.json`. `csm delegar --stats` compara
o gasto com e sem ele.
```

- [ ] **Step 3: Full automated check**

Run: `./scripts/go test ./... -race && ./scripts/go vet ./...`
Expected: every package `ok`

- [ ] **Step 4: Commit**

```bash
git add README.md
git commit -m "docs: csm delegar and context-mode"
```

- [ ] **Step 5: End-to-end with the real Claude (manual, spends tokens; ask the user before running)**

Build and use the local binary: `./scripts/go build -o /tmp/csm ./cmd/csm` (or the scratchpad dir).

1. `csm doctor` without context-mode → "context-mode ausente" lines and the install commands. `csm delegar "x"` → exit 4 with the message; `csm delegar --sem-context-mode "x"` starts.
2. Install the plugin on the primary → `csm doctor` shows "plugin (todas as contas)" for every account.
3. Throwaway git repo: `csm delegar "crie hello.txt com 'oi'; critério: arquivo existe com oi"` → APROVADO, `arquivos:` shows only hello.txt, executor and validator on accounts other than the caller when possible; `git status` / `git stash list` unchanged apart from hello.txt.
4. A task the validator must reject first (e.g. "crie x.txt com 'a'; critério: conteúdo 'b'") → second round on the same account, final report.
5. `csm modo balancear && csm status --refresh` → mode line and order make sense against real usage.
6. `csm run` → inside Claude, ask it to delegate a small task in background; confirm it calls `csm delegar` with `--pastas` and reads the report.
7. `csm use <conta-sem-rodizio>` → a delegation stays on that account (report note).
8. Uncommitted change in the repo + two delegations with different `--pastas` in parallel → both changes land, each report's diff shows only its own; a third on a busy path prints "esperando…".
9. Open a delegation in background, then end the Claude session (`/exit`) → `csm: 1 delegação(ões) ainda rodando`; `csm delegar --aguardar <id>` later prints the report.
10. With context-mode installed, a delegation that runs tests → the executor uses `ctx_*` tools (visible in its transcript) and the limit marker of csm's Stop hook still appears in `~/.claude-profiles/.limit/` during the run (both hook sets coexist).

Report results to the user; do not claim success on steps not run.
