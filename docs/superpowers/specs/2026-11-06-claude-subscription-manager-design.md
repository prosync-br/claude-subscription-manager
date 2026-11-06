# claude-subscription-manager (`csm`) — Design

Date: 2026-11-06
Status: draft, awaiting review

## Goal

Let one person use N Claude subscriptions (accounts) in Claude Code on the same
machine, switching between them without re-login and without losing settings
or sessions. When the active account nears its usage limit, `csm` warns and,
on exit, relaunches Claude Code on the account with the most remaining usage,
resuming the same conversation.

Must be easy for other people to install: single static binary, no runtime.

## Non-goals (v1)

- Windows (symlinks need Developer Mode/admin; deferred to v2).
- Switching accounts inside a running Claude Code process (not possible; the
  process is bound to one login).
- Pooling or bypassing limits of a single account.
- Reading, printing, copying or transferring credentials/tokens.

## Platforms and stack

- macOS (arm64, amd64) and Linux (arm64, amd64).
- Go, standard library only. Single binary `csm`.
- Releases built by GitHub Actions (goreleaser or plain `go build` matrix).
- Install: `curl -fsSL https://raw.githubusercontent.com/<owner>/claude-subscription-manager/main/install.sh | sh`
  (`<owner>` = GitHub account chosen at first release; downloads binary for OS/arch,
  verifies SHA-256 checksum, installs to `~/.local/bin`). Homebrew tap optional
  later.

## Core mechanism

Claude Code honors `CLAUDE_CONFIG_DIR`. Each extra account gets its own config
dir; launching `claude` with that env var uses that account's login.

- **Primary profile** (`principal` by default, name configurable at first run):
  the user's existing setup — `~/.claude` + `~/.claude.json`, launched with
  `CLAUDE_CONFIG_DIR` unset. `csm` never modifies or deletes it.
- **Extra profiles**: `~/.claude-profiles/<name>/`, mode `0700`, launched with
  `CLAUDE_CONFIG_DIR=~/.claude-profiles/<name>`.
- Registry: `~/.claude-profiles/csm.json`
  `{ "version": 1, "primary": "principal", "profiles": ["conta2", ...], "warnThreshold": 95, "pollSeconds": 30 }`

### Critical assumption — verified first (spike, task 1 of plan)

Each `CLAUDE_CONFIG_DIR` must keep its own login:
- macOS: separate Keychain item per config dir (expected:
  `Claude Code-credentials` for default, suffixed variant otherwise).
- Linux: `<config dir>/.credentials.json`.
- Also confirm where `.claude.json` lives for a custom dir
  (expected `<config dir>/.claude.json`).

If macOS does NOT separate logins, stop and present the fallback to the user
before building further (fallback: `csm` swaps the Keychain item on switch —
more invasive, needs explicit approval).

## What is shared vs per-account

Shared via symlink from the profile dir to the primary `~/.claude/<entry>`
(created only for entries that exist in primary; missing ones skipped):

- Config: `CLAUDE.md`, `settings.json`, `rules`, `agents`, `commands`,
  `skills`, `plugins`, `hooks`, `statusline-command.sh`, plus any extra entry
  listed in `csm.json` `extraShared` (e.g. `get-shit-done`).
- Sessions: `projects`, `history.jsonl`, `file-history`, `plans`, `tasks`,
  `todos`.

Per-account (never linked, never copied): credentials, `.claude.json`
(generated), `cache`, `daemon*`, `stats-cache.json`, `telemetry`, `statsig`,
`ide`, `session-env`, `shell-snapshots`, `jobs`, `sessions`, `state`, and
anything else not in the shared list.

`.claude.json` for a new profile: created with only `mcpServers` and `projects`
copied from primary `~/.claude.json`, plus `hasCompletedOnboarding: true`.
Never copies `oauthAccount`, `userID`, `cachedUsageUtilization` or caches.

## Commands

| Command | Behavior |
|---|---|
| `csm add <name>` | Validate name (`[a-z0-9-]{1,32}`, not primary, unique). Create dir 0700, symlinks, `.claude.json`. Register. Launch `claude` in profile so user runs `/login`. |
| `csm remove <name>` | Refuse primary. Confirm `[y/N]` (`--yes` skips). Remove symlinks with `os.Remove` (never follows), then remaining dir — only if resolved path is inside `~/.claude-profiles`. macOS: delete that profile's Keychain item. Unregister. |
| `csm list` | Profiles, which is primary. |
| `csm status` | Per profile: 5h % and reset, 7d % and reset, logged in yes/no, data age (stale marker if older than poll window or account not used since). |
| `csm use <name> [-- claude args]` | Launch Claude on that profile (no auto-switch). |
| `csm run [-- claude args]` | Auto mode (below). |
| `csm sync` | Re-copy `mcpServers` from primary into every profile's `.claude.json`; recreate missing symlinks. |
| `csm doctor` | Check symlink targets, per-profile login presence, usage cache readability, Claude Code version. |

## Usage reading

Source: `cachedUsageUtilization` in each profile's `.claude.json`
(internal, undocumented Claude Code key). Fields used:
`utilization.five_hour.{utilization,resets_at}` and
`utilization.seven_day.{utilization,resets_at}`, `fetchedAtMs`.

- If `resets_at` is in the past → that window counts as 0%.
- Effective usage = max(5h, 7d).
- Missing/unparseable key → usage "unknown"; never crash. `run` treats unknown
  as lowest priority and prints a one-line warning that auto mode is degraded.

## Usage refresh (added 2026-11-06)

`claude -p` does not write `cachedUsageUtilization`; only the interactive UI
does. `internal/refresh` starts `claude` in a pseudo-terminal
(`github.com/creack/pty`, build-time dependency only) in
`~/.claude-profiles/.refresh`, accepts the folder-trust dialog (default is
"No, exit", so it sends Down+Enter), waits for the ready footer
(`shift+tab`/`shortcuts`), types `/usage`, waits until `fetchedAtMs` changes,
then `Esc` + `/exit`. No model call, no usage spent. Timeout 45s → old data kept.

- `csm refresh [names]`, `csm status --refresh`.
- `csm run`: before choosing, refreshes logged-in profiles whose data is
  unknown or older than 1h (in parallel); before offering a switch, refreshes
  the target and re-evaluates.

## `csm run` flow

1. Read usage for all profiles. Pick lowest effective usage (ties → primary,
   then registry order). Unknown ranks last.
2. Spawn `claude` with inherited stdin/stdout/stderr and profile env; forward
   SIGINT/SIGTERM handling to child (csm ignores SIGINT while child runs).
3. Watcher goroutine every `pollSeconds`: re-read active profile usage. When
   effective usage crosses `warnThreshold` (once per window), send desktop
   notification: macOS `osascript -e 'display notification ...'`, Linux
   `notify-send` if present. Never writes to the terminal while Claude runs.
4. On child exit: if active profile effective usage ≥ threshold, pick next
   best profile below threshold and prompt
   `Trocar para <name> (<pct>%) e continuar a conversa? [S/n]`. Yes → spawn
   `claude --continue` on it (extra args preserved), loop to step 3. No or no
   candidate → exit; if no candidate, print soonest reset time.
5. Exit code = Claude's last exit code.

Note: `--continue` resumes the latest session for the current directory;
works across profiles because `projects` is shared.

## Security

- Never read, print, log or copy tokens/credentials. Keychain is only touched
  to delete a removed profile's item (by service name).
- All deletes restricted to paths inside `~/.claude-profiles` after
  `filepath.EvalSymlinks` of the parent; symlinks removed without following.
- Primary profile is read-only for `csm` (reads `~/.claude.json` to copy
  `mcpServers`/`projects`; never writes it).
- Profile dirs 0700, generated `.claude.json` 0600.
- `install.sh` verifies checksums; no sudo.

## Error handling

- `claude` not on PATH → clear error with install hint.
- Name collisions, invalid names, missing profile → error, exit 1.
- Broken symlink (primary entry removed) → `doctor` reports, `sync` fixes.
- Concurrent use of two profiles is allowed (separate session files in shared
  `projects`).

## Code layout

```
cmd/csm/main.go          CLI parsing, dispatch
internal/paths           home, primary dir, profiles dir resolution
internal/registry        csm.json load/save
internal/profile         add/remove/link/sync (filesystem ops)
internal/claudejson      read/write .claude.json subsets
internal/usage           parse cachedUsageUtilization, effective usage, ranking
internal/credentials     per-OS login presence check + macOS keychain delete
internal/runner          spawn claude, watcher, switch loop
internal/notify          per-OS notification
install.sh, .github/workflows/release.yml
```

## Testing

- `go test ./...`, HOME pointed at `t.TempDir()`.
- profile: add creates expected links/perms, skips missing entries; remove
  never touches symlink targets, refuses primary and paths outside root.
- claudejson: copies only allowed keys.
- usage: past resets → 0, max of windows, unknown handling, ranking/ties.
- runner: uses a fake `claude` script on PATH (exits with code, writes usage
  file) to test switch prompt and `--continue` relaunch.
- credentials/notify behind small interfaces; faked in tests.
