# Manual account switch (`csm trocar`, `/trocar`)

## Goal

From inside a Claude session opened by csm, move the same conversation to
another account on demand: "I'm on claudeADM, continue on principal".

## How it works

1. **Switch request file.** When `launch` runs with a limit handler (every
   `csm run`/`csm use` that drives a conversation), it creates the path
   `LimitDir()/<id>.trocar` (same id as the hook marker) and exports it to
   Claude as `CSM_SWITCH`. The inherited `CSM_SWITCH` is dropped like
   `CSM_PROFILE`.
2. **`csm trocar [perfil]`.** Reads `CSM_SWITCH` and `CSM_PROFILE`, validates
   the target (rules below), writes the profile name to the request file
   (tmp + rename) and prints `csm: trocando de <atual> para <alvo>...`.
3. **Runner.** `watchLimit` also checks the request file every tick. When it
   holds a name, it removes the file and closes Claude the same way as on the
   limit (SIGTERM, Kill after 5s). `launch` reports the target as manual.
4. **drive.** On a manual target: print
   `csm: trocando de <atual> para <alvo> (pedido seu).`, `carryTrust`,
   `moveSession`, `current = first = alvo`, and reopen with
   `session.NextArgs` (`--resume <id>`, no "continue" prompt: the user decides
   what comes next). The chosen account becomes the preferred one for the rest
   of the run, so the automatic switch at the limit keeps working from there.
5. **Session id.** Every hook marker (not just the limit ones) updates the
   session id `drive` tracks, so a switch after `/clear` resumes the current
   conversation. Without any id, the existing `ChangedSince` fallback applies.

## Rules for `csm trocar`

| Case | Result |
|---|---|
| No `CSM_SWITCH` | error: this Claude was not opened by csm; quit and run `csm use <perfil>` |
| No name | best other account by the current mode (`pick` over `pool(current)`); error if none |
| Unknown profile | error |
| Same as current | message, exit 0, nothing written |
| Not logged in | error, suggests `csm use <perfil>` + `/login` |
| Inactive subscription | error |
| At the limit (effective ≥ 100%) | error with the reset time |
| Rotation off | allowed (explicit request) |

## `/trocar` command

`~/.claude/commands/trocar.md` (shared by every profile through the
`commands` symlink) runs `` !`csm trocar $ARGUMENTS` `` and tells the model to
answer only "ok". It costs one short reply, which the close may cut; the
conversation resumes normally. Installed by hand, not managed by csm. Typing
`! csm trocar <perfil>` does the same without a model reply.

## Testing

- runner: a switch request closes the fake Claude and reopens it on the
  requested profile with `--resume <id>` and no prompt; the transcript gets an
  owner record for the new account; the requested account becomes `first`.
- runner: a non-limit hook marker updates the session id used on resume.
- `SwitchTarget`: every refusal above, same-account no-op, no name picks the
  best other account, rotation-off target allowed.
