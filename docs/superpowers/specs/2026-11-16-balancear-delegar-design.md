# Modo balancear + `csm delegar` — Design

Date: 2026-11-16
Status: draft, awaiting review

## Goal

Spread usage across all rotating accounts instead of burning one to its limit,
favouring accounts whose weekly tokens expire first, without paying to re-read
a big conversation on another account.

Two parts, built in this order:

- **A. Modo balancear:** `csm run` opens on the account with the highest
  urgency score. No mid-conversation switch just to balance: the prompt cache
  is per account, so a switch re-reads the whole context.
- **B. `csm delegar`:** the main conversation (orchestrator) stays on its
  account and hands self-contained tasks to other accounts via headless
  `claude -p`. Another account validates the result. Workers start with a short
  brief, never with the orchestrator's context.

Inspired by the `orquestracao-multicontas` skill (coordinator + tracks +
reviewer). csm automates its core loop; the skill's file mailboxes, cron
resumes, watcher and `PASSAGEM.md` are not needed because `csm delegar` is
synchronous and csm already resumes after a limit.

## Non-goals

- Switching a running conversation to another account to balance usage.
- Git worktrees: workers always run in the user's folder, so build and tests
  use one stack and nothing needs merging.
- Committing: csm never commits; the user or the orchestrator does.
- Persistent cross-account memory (ai-memory etc.): native memory under
  `projects/` is already shared, and a global store would mix the company
  account's memory with personal ones.
- Per-track test databases: project-specific, belongs in the brief.

## A. Modo balancear

### Urgency score — `internal/usage`

`Balance(c []Candidate, exclude []string, maxPct float64, now time.Time) []Candidate`
returns eligible candidates, best first.

- Eligible: `Known`, `Effective(now) < maxPct`, name not in `exclude`.
- `weeklyLeft = 100 - SevenDay.At(now)`
- `hours = max(1, SevenDay.ResetsAt - now in hours)`; no weekly date → 168.
- `urgency = weeklyLeft / hours` (percent per hour to spend so nothing expires).
- `fiveHourRoom = (100 - FiveHour.At(now)) / 100`.
- `score = urgency * fiveHourRoom`, higher first. Ties: lower `Effective`,
  then input order (stable sort).

Example: account X resets weekly in 24h with 50% left (urgency ≈ 2.08);
account Y resets in 144h with 80% left (≈ 0.56). Both 5h windows empty → X.
X at 90% of its 5h window → X ≈ 0.21 < Y ≈ 0.56 → Y.

`Rank`/`Next` stay unchanged for `rodizio`.

### Registry — `internal/registry`

New fields (English JSON keys, like the existing ones):

| Field | JSON | Default | Meaning |
|---|---|---|---|
| `Mode` | `mode` | `"rodizio"` | `"rodizio"` or `"balancear"` |
| `BrakePct` | `brakePct` | `85` | delegar only picks workers whose 5h window is below this |
| `RequireContextMode` | `requireContextMode` | `true` | delegar refuses to run without context-mode |

`RequireContextMode` is a `*bool` so a missing key means `true`.
`ValidMode(s)`, `(r Registry) ModeOrDefault()`, `(r Registry) Brake()`,
`(r Registry) ContextModeRequired()`.

### Runner — `internal/runner`

- `Runner.Mode string` ("" → registry mode).
- `pick(cands, current, now)`: `balancear` → first of `usage.Balance(cands,
  []string{current}, WarnThreshold, now)`; `rodizio` → `usage.Next`. Used by
  `Auto` (open) and `pickNext` (limit switch). The limit switch works in both
  modes.
- `env(name)` adds `CSM_PROFILE=<name>` (and `CSM_SESSION`, see Detached runs).
- `launch` adds `--append-system-prompt <orchestratorPrompt>` when csm drives
  the session (`onLimit != nil`), the run pool has ≥ 2 accounts and the current
  account rotates. Skipped when the user passed `--system-prompt*` or
  `--append-system-prompt*` (same shape as `hasSettings`). The prompt (~200
  tokens, cached) says:
  - delegate self-contained tasks with `csm delegar`; the brief carries what to
    do, exact `file:line`, `--pastas`, done criterion and test command; never
    "read everything to understand";
  - do work that fits in ~10 tool calls yourself (delegating has a fixed cost);
  - split by vertical slice (whole module), not by layer;
  - run long delegations with `run_in_background`; read the report, don't redo
    the work;
  - never pass `--sem-context-mode` unless the user asks.

### CLI — `cmd/csm`

- `csm modo` shows the default; `csm modo rodizio|balancear` saves it.
- `csm run --balancear` / `--rodizio` override for one run (stripped before
  args reach Claude, like `--dsp`).
- `csm status` prints the mode; in `balancear` it lists accounts in score order.

## B. `csm delegar`

```
csm delegar "<tarefa>" | --arquivo <f> | -        # task text, file or stdin
  [--pastas a/,b/] [--conta X] [--rodadas 2]
  [--model M] [--model-validador sonnet] [--dsp]
  [--sem-validar] [--sem-context-mode]
csm delegar --stats
csm delegar --aguardar <did> | --relatorio <did> | --lista | --cancelar <did>
```

Package `internal/delegate`, with small files by concern: `delegate.go` (flow),
`snapshot.go` (git trees), `claim.go`, `runs.go` (detached runs, meta, report),
`stats.go`, `prompts.go`.
`paths.Paths` gains `DelegarDir()`.

### Flow

1. **Context-mode check** (see below). Missing and required → exit 4, before
   anything else runs.
2. **Origin account:** `CSM_PROFILE` ("" → primary). Origin with rotation off →
   the task runs only on it (company context never leaves), and the report says
   so. `--conta X` forces an account (it must exist; rotation-off origin still
   only allows itself).
3. **Claim:** a per-folder claims file
   `DelegarDir()/claims-<sha1(cwd)[:12]>.json` (`DelegarDir()` =
   `ProfilesRoot()/.delegar`), guarded by a short `syscall.Flock` on a sibling
   `.lock` file, lists active claims `{pid, paths}`. To claim: lock, drop
   entries whose pid is dead, check overlap, and either add own entry and
   unlock, or unlock, print `csm: esperando <path>...` once and retry every 2s.
   Without `--pastas` the claim is the whole folder (`"."`), which overlaps
   everything. Paths are cleaned and relative to cwd; `a` overlaps `a/b` and
   vice versa. The entry is removed on exit (deferred, and on SIGINT/SIGTERM);
   a crashed run is cleaned by the dead-pid rule.
4. **Fresh usage:** `refreshStale` with `StaleAfter = 15m`.
5. **Snapshot A:** temp index (`GIT_INDEX_FILE=<tmp>` → `git add -A` →
   `git write-tree`). Never touches the user's index, branch or stash. Not a
   git repo → no snapshots, the validator inspects files, and the report says so.
6. **Worker:** account W = first of `Balance(pool, nil, BrakePct, now)`, where
   `pool` is the origin's run pool minus accounts lacking context-mode (when
   required). Runs, with `env(W)` and `carryTrust(origin, W)`:
   ```
   claude -p <workerPrompt> --session-id <id> --output-format json
     --json-schema <worker schema> --permission-mode acceptEdits
     --settings <hookSettings(marker)> --disallowedTools <git rules>
     [--model M] [--dangerously-skip-permissions]
   ```
   Worker schema: `{feito: boolean, resumo: string, duvidas: string[]}`.
   Limit hit (marker + `hookEvent.limited()`): W stays out for the rest of
   this delegation (runs are short, so no `retryAfter` comeback), pick the
   next account, resume with `--resume <id> continue`. No account left →
   exit 3 with the soonest reset.
7. **Snapshot B**, then `git diff A B [-- pastas]` is exactly the worker's
   change. With `--pastas`, csm checks `git diff --name-only A B` itself: any
   path outside them is a blocking problem (no model needed).
8. **Validator** (skipped with `--sem-validar`): account V = first of
   `Balance(pool, [W], WarnThreshold, now)`, else W. Model `--model-validador`
   (default `sonnet`). Same flags minus `acceptEdits` and never
   `--dangerously-skip-permissions` (only the worker gets it, and only with an
   explicit `--dsp`; the orchestrator prompt forbids adding it unasked); `--disallowedTools`
   adds `Edit,Write,NotebookEdit` to the git rules. Bash stays allowed so it can
   run the brief's tests. Schema:
   `{aprovado: boolean, problemas: [{bloqueante: boolean, onde: string, oque: string}]}`.
   Only blocking problems fail it.
9. **Retry:** failed → resume the worker on W (`--resume <id>`, its cache is
   still warm) with the blocking problems; then re-validate with only those
   problems plus the new diff. Up to `--rodadas` (default 2) extra rounds.
10. **Report** on stdout (the orchestrator reads it, so it stays short):

    ```
    csm delegar: APROVADO | REPROVADO | ERRO
    executor: <W>  validador: <V>  rodadas: <n>
    resumo: <worker resumo>
    arquivos: <git diff --stat A B>
    problemas pendentes:
    - [bloqueante] <onde>: <oque>
    dúvidas do executor: ...
    ```

Exit codes: 0 approved (or done with `--sem-validar`), 1 rejected or worker
error, 2 usage error, 3 no account available, 4 context-mode missing,
5 report not ready yet (`--relatorio`).

Steps 1–2 (context-mode check, origin) run in the parent, so their errors come
back at once; steps 3–10 run in the detached runner (see Detached runs).

### Detached runs

Problem: the orchestrator may run `csm delegar` with `run_in_background`. When
the orchestrator's account hits the limit, `watchLimit` sends SIGTERM to Claude
(then `Kill` after 5s). A `csm delegar` child of Claude would likely die with
it, and even if it survived, its report would go to a closed session. So the
flow above runs in a detached process, and the report lives in a file.

1. **Start.** `csm delegar ...` creates id `<did>` and `DelegarDir()/runs/<did>/`
   with `meta.json`:
   `{did, pid, origin, session, cwd, paths, startedAt, state, exitCode}`,
   `state` = `running | done | delivered | cancelled`. It then starts
   `csm delegar --executar <did>` with `SysProcAttr{Setsid: true}` (own
   session and process group, outside Claude's), stdin `/dev/null`,
   stdout/stderr to `runs/<did>/log`. Task text goes to `runs/<did>/tarefa.md`
   (0600), deleted when the run ends. Closing Claude no longer kills the run.
2. **Parent waits.** The parent polls every 1s for `runs/<did>/relatorio.md`
   and whether the child pid lives, prints the report, sets `delivered` and
   exits with the child's `exitCode`. Child died without a report → ERRO
   report from the log tail, exit 1. Parent killed → child goes on and writes
   the report anyway.
3. **Orchestrator session.** `Runner.env` also exports `CSM_SESSION=<id>`; it
   follows the session id the hook reports (same `id` that `drive` already
   tracks). Stored in `meta.session`.
4. **Resume on the next account.** When `drive` switches accounts on the limit,
   `continueArgs` sends `continue` plus at most 3 lines, only when the session
   has runs not yet delivered:
   `Delegações desta sessão: <did> pronta → csm delegar --relatorio <did>; <did2> rodando → csm delegar --aguardar <did2> (em background).`
   No pending runs → plain `continue`, as today.
5. **Commands.**
   - `csm delegar --aguardar <did>`: wait, print, mark delivered.
   - `csm delegar --relatorio <did>`: print if done (marks delivered); exit 5
     while still running.
   - `csm delegar --lista`: runs of the current folder (did, state, paths, age).
   - `csm delegar --cancelar <did>`: SIGTERM to the run's process group, claim
     released, state `cancelled`.
6. **Normal exit of `csm run`/`csm use`.** With runs still going:
   `csm: 2 delegações ainda rodando (csm delegar --lista).` They keep running;
   csm never cancels them on its own.
7. **Claims** record the detached runner's pid, not the parent's.
8. **Cleanup.** Runs `delivered`/`cancelled` older than 7 days are deleted at
   the start of each `csm delegar`.
9. **Orchestrator prompt** gains: "se o csm disser que há delegações pendentes
   ao retomar, busque os relatórios antes de continuar."

Reading and writing `meta.json` goes through write-temp-then-rename (same as
`registry.Save`), so readers never see half a file.

### Allowed tools

`claude -p` cannot ask for permission, so anything not allowed is refused.
Worker and validator get `--allowedTools` with read tools (`Read`, `Grep`,
`Glob`, `cat`, `ls`, `grep`, `head`, `tail`, `wc`, `git diff/status/show/log`)
plus every `--permitir <rule>` (test and build commands). context-mode's
MCP tools need the same: both get `ctx_search`, `ctx_index`, `ctx_stats`;
the worker also gets `ctx_execute`, `ctx_execute_file`, `ctx_batch_execute`
(where the savings come from). The validator gets those only through an
explicit `--permitir ctx_execute` (code execution without isolation); its
prompt says to run tests through Bash, where `--permitir` rules apply. As a
second layer, csm snapshots the tree before and after validation; any change
under the delegation's paths is a blocking problem and the run stops. The user's own
`allow` rules in `settings.json` still apply. Found in the real end-to-end run:
without this the validator could not even `cat` a file.

### Git rules for workers and validator

`--disallowedTools` blocks `git stash`, `checkout`, `switch`, `reset`,
`restore`, `clean`, `rebase`, `merge`, `add`, `commit` (the skill's lesson: a
subagent's `git stash` took the other tracks' uncommitted work). The prompts
repeat the rule. Rule syntax (code.claude.com/docs/en/permissions): each
command gets `Bash(git <cmd>)` and `Bash(git <cmd> *)`. These rules match the
command text Claude writes, not every way to run git (`git -C . stash` slips
through), so they are a guard rail, not a security boundary; the prompt
carries the same rule.

### Context-mode: required, with an escape

[context-mode](https://glama.ai/mcp/servers/mksglu/claude-context-mode) keeps
large tool outputs (tests, logs, builds) out of the context and returns only
what is asked. Workers that build and test would be costly without it.

- **Detection** — `claudejson.ContextMode(primaryDir, configJSON, cwd) (how string, state State)`
  with `State` = `Present | Absent | Unknown`:
  - plugin `context-mode@*` in `<primary>/plugins/installed_plugins.json` and
    `true` in `enabledPlugins` of `<primary>/settings.json` (both shared across
    accounts) → `Present`, how = `plugin`;
  - MCP server `context-mode` in the account's `.claude.json` `mcpServers`, in
    `projects[cwd].mcpServers`, or in `<cwd>/.mcp.json` → `Present`, how = `mcp`;
  - read or parse error → `Unknown` (internal formats; never fail on them).
- **delegar:** origin `Absent` and required → exit 4:
  `csm: o delegar precisa do context-mode (economiza tokens nos executores). Instale: <cmds>. Para rodar sem: --sem-context-mode.`
  A candidate account `Absent` leaves the pool, and the report suggests
  `csm sync`. `Unknown` proceeds with a one-line warning on stderr.
- **Escape:** `--sem-context-mode` for one run, or `"requireContextMode": false`.
- **doctor:** one line per account, `context-mode: plugin (todas as contas) | MCP | ausente | desconhecido`,
  with install commands when absent
  (`/plugin marketplace add mksglu/claude-context-mode`,
  `/plugin install context-mode@context-mode`) and `csm sync` when an
  MCP install is missing on some account.
- `csm run` and modo balancear never require it.

### Stats

Every worker and validator run appends one line to
`DelegarDir()/stats.jsonl`:
`{at, account, role, round, contextMode, seconds, costUsd, usage{input, output, cacheRead, cacheWrite}}`
taken from `claude -p --output-format json`. **Never the task text.**
`csm delegar --stats` prints average tokens and cost per task, with and without
context-mode, and per account. A missing or broken file → empty stats, no error.

## Error handling

- `claude` not on PATH, unknown account, bad flags → exit 2 with usage line.
- Worker JSON unparsable → ERRO report with the last 20 lines of output, exit 1.
- Git command failure in snapshots → continue without diff, report says so.
- Claim/lock file errors → exit 1 (never run unclaimed).
- Ctrl+C → forwarded to the running `claude`, locks released by the OS.

## Testing

TDD, standard library only, existing patterns (`t.TempDir()`, injected
`Now`). The `claude -p` stand-in shell script lives in `internal/fakeclaude`,
shared by the `delegate` and `cmd/csm` tests.

- `usage`: `Balance` — urgency wins, low 5h room lowers the score, above
  `maxPct` excluded, `exclude`, no weekly date → 168h, unknown excluded, ties.
- `registry`: new fields load/save, defaults (missing `requireContextMode` →
  true), invalid mode rejected.
- `runner`: `Auto` in balancear opens the top score; `pickNext` uses the mode;
  `CSM_PROFILE` in env; `--append-system-prompt` only when csm drives the
  session, pool ≥ 2, account rotates, and the user passed no system prompt.
- `claudejson`: `ContextMode` plugin enabled / installed but disabled / MCP in
  user, project and `.mcp.json` / broken JSON → Unknown.
- `delegate` (fake `claude -p` that edits a file and prints JSON; temp git repo):
  diff holds only the worker's change; user's index, branch and stash untouched;
  worker sees uncommitted user changes; validator rejects → new round on the
  same account with only the reopened problems; limit → resume elsewhere;
  rotation-off origin stays on itself; above-brake account skipped; claims:
  no `--pastas` serializes, distinct `--pastas` run in parallel, `a` vs `a/b`
  waits, dead-pid entry is dropped;
  change outside `--pastas` → blocking; git rules in args; context-mode missing
  → exit 4 without calling claude; escapes work; candidate without it leaves
  the pool; stats line per run without task text; `--stats` aggregates.
- `delegate` detached runs: parent killed mid-run → child finishes,
  `relatorio.md` and `state=done` exist, `tarefa.md` gone; `--aguardar` prints
  and marks delivered; `--relatorio` exit 5 while running; `--cancelar` kills
  the group and frees the claim; child dies without report → ERRO from log;
  7-day cleanup; claim holds the child's pid.
- `runner`: limit switch with a pending run of the session → resume prompt
  lists the did with the right command; no pending → plain `continue`;
  `CSM_SESSION` follows the hook's session id; normal exit warns about running
  delegations.
- End to end (phase B): orchestrator starts a background delegation, fake hook
  forces the limit → Claude closed, delegation finishes, next account gets the
  pending line, `--relatorio` works.
- `cmd/csm`: parsing for `modo`, `run --balancear/--rodizio`, `delegar`;
  doctor's context-mode line.
