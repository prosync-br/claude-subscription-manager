# claude-subscription-manager (`csm`) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Single-binary CLI that manages N Claude Code subscriptions via per-account `CLAUDE_CONFIG_DIR` profiles, sharing config + sessions by symlink and auto-switching account when usage nears the limit.

**Architecture:** Go stdlib-only CLI. Small `internal/*` packages (paths, registry, usage, claudejson, credentials, profile, notify, runner) wired by `cmd/csm/main.go`. Primary account = untouched `~/.claude`; extra accounts in `~/.claude-profiles/<name>`. Usage read from Claude Code's `cachedUsageUtilization` cache in each profile's `.claude.json`.

**Tech Stack:** Go (stdlib only, module `go 1.22`), project-local toolchain via `scripts/go`, POSIX `sh` for install script, GitHub Actions for CI and releases.

Spec: `docs/superpowers/specs/2026-11-06-claude-subscription-manager-design.md`

## File map

```
scripts/go                         project-local Go toolchain wrapper (downloads into .tools/)
go.mod
cmd/csm/main.go                    CLI dispatch + commands + status table
cmd/csm/main_test.go
internal/paths/paths.go            filesystem layout
internal/registry/registry.go      csm.json load/save, name validation
internal/usage/usage.go            parse usage cache, effective %, ranking
internal/claudejson/claudejson.go  create/sync profile .claude.json
internal/credentials/credentials.go per-OS login presence + delete
internal/profile/profile.go        create/link/broken/delete profile dirs
internal/notify/notify.go          desktop notification
internal/runner/runner.go          launch claude, watcher, auto-switch loop
install.sh
.github/workflows/ci.yml, release.yml
README.md
```

All commands below run from `/Users/daniloryan/dev/claude-subscription-manager`.

---

### Task 1: Spike — verify per-profile login separation (manual, with user)

No code. Confirms the spec's critical assumption. **Needs the user to log in once.**

- [ ] **Step 1: Launch Claude Code on a throwaway config dir**

Ask the user to run (in their own terminal, via `!` prefix is fine):
```bash
CLAUDE_CONFIG_DIR="$HOME/.csm-spike" claude
```
Inside: `/login` with the **second** account, then `/exit`.

- [ ] **Step 2: Inspect results (no secrets printed)**

```bash
security dump-keychain 2>/dev/null | grep '"svce"' | grep 'Claude Code'
ls -la "$HOME/.csm-spike"
printf '%s' "$HOME/.csm-spike" | shasum -a 256 | cut -c1-8
```
Expected: two services — `Claude Code-credentials` and `Claude Code-credentials-<8 hex>`; the 8 hex equal the shasum output; `.claude.json` exists inside `~/.csm-spike`.

- [ ] **Step 3: Confirm primary login intact**

User runs `claude`, then `/status` → shows account 1, no login prompt. `/exit`.

- [ ] **Step 4: Decide**

- All expected → continue with plan as written.
- Service name differs → record the exact rule; adjust `KeychainService` + its test in Task 5 before implementing.
- `.claude.json` elsewhere → adjust `ProfileJSON` in Task 3.
- Only one service (primary overwritten) → STOP, present Keychain-swap fallback to user (spec "Critical assumption").

- [ ] **Step 5: Clean up spike**

```bash
security delete-generic-password -s "Claude Code-credentials-$(printf '%s' "$HOME/.csm-spike" | shasum -a 256 | cut -c1-8)" >/dev/null
rm -rf "$HOME/.csm-spike"
```

---

### Task 2: Toolchain bootstrap + module skeleton

**Files:**
- Create: `scripts/go`, `.gitignore`, `go.mod`, `cmd/csm/main.go` (temporary)

- [ ] **Step 1: Write `scripts/go`**

```sh
#!/bin/sh
# Project-local Go: downloads the official toolchain into .tools/go on first use.
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
TOOLS="$ROOT/.tools"
GODIR="$TOOLS/go"
if [ ! -x "$GODIR/bin/go" ]; then
  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  arch=$(uname -m)
  case "$arch" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) echo "arch não suportada: $arch" >&2; exit 1 ;; esac
  ver=$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -n1)
  file="$ver.$os-$arch.tar.gz"
  tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
  echo "scripts/go: baixando $file..." >&2
  curl -fsSL "https://dl.google.com/go/$file" -o "$tmp/$file"
  expected=$(curl -fsSL "https://dl.google.com/go/$file.sha256")
  if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum "$tmp/$file" | awk '{print $1}'); else actual=$(shasum -a 256 "$tmp/$file" | awk '{print $1}'); fi
  [ "$expected" = "$actual" ] || { echo "scripts/go: checksum inválido" >&2; exit 1; }
  mkdir -p "$TOOLS"
  tar -C "$TOOLS" -xzf "$tmp/$file"
fi
export GOROOT="$GODIR" GOPATH="$TOOLS/gopath" GOCACHE="$TOOLS/cache" GOMODCACHE="$TOOLS/gopath/pkg/mod" GOTOOLCHAIN=local
exec "$GODIR/bin/go" "$@"
```

- [ ] **Step 2: `.gitignore`, `go.mod`, temporary main**

`.gitignore`:
```
.tools/
build/
dist/
```
`go.mod`:
```
module claude-subscription-manager

go 1.22
```
`cmd/csm/main.go`:
```go
package main

import "fmt"

var version = "dev"

func main() { fmt.Println("csm", version) }
```

- [ ] **Step 3: Verify**

Run: `chmod +x scripts/go && ./scripts/go version && ./scripts/go run ./cmd/csm`
Expected: `go version go1.x.y ...` then `csm dev`.

- [ ] **Step 4: Commit**

```bash
git add scripts/go .gitignore go.mod cmd/csm/main.go
git commit -m "chore: project-local go toolchain and module skeleton"
```

---

### Task 3: `internal/paths`

**Files:** Create `internal/paths/paths.go`, `internal/paths/paths_test.go`

- [ ] **Step 1: Failing test**

```go
package paths

import "testing"

func TestLayout(t *testing.T) {
	p := Paths{Home: "/h"}
	cases := [][2]string{
		{p.PrimaryDir(), "/h/.claude"},
		{p.PrimaryJSON(), "/h/.claude.json"},
		{p.ProfilesRoot(), "/h/.claude-profiles"},
		{p.Registry(), "/h/.claude-profiles/csm.json"},
		{p.ProfileDir("x"), "/h/.claude-profiles/x"},
		{p.ProfileJSON("x"), "/h/.claude-profiles/x/.claude.json"},
		{p.ConfigDir("x", false), "/h/.claude-profiles/x"},
		{p.ConfigDir("x", true), "/h/.claude"},
		{p.ConfigJSON("x", false), "/h/.claude-profiles/x/.claude.json"},
		{p.ConfigJSON("x", true), "/h/.claude.json"},
	}
	for _, c := range cases {
		if c[0] != c[1] {
			t.Errorf("got %q want %q", c[0], c[1])
		}
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/paths/` → `undefined: Paths`

- [ ] **Step 3: Implement**

```go
package paths

import (
	"os"
	"path/filepath"
)

// Paths resolves every location csm touches, relative to a home directory.
type Paths struct{ Home string }

func FromEnv() (Paths, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	return Paths{Home: h}, nil
}

func (p Paths) PrimaryDir() string             { return filepath.Join(p.Home, ".claude") }
func (p Paths) PrimaryJSON() string            { return filepath.Join(p.Home, ".claude.json") }
func (p Paths) ProfilesRoot() string           { return filepath.Join(p.Home, ".claude-profiles") }
func (p Paths) Registry() string               { return filepath.Join(p.ProfilesRoot(), "csm.json") }
func (p Paths) ProfileDir(name string) string  { return filepath.Join(p.ProfilesRoot(), name) }
func (p Paths) ProfileJSON(name string) string { return filepath.Join(p.ProfileDir(name), ".claude.json") }

// ConfigDir is the Claude config dir of a profile (primary → ~/.claude).
func (p Paths) ConfigDir(name string, primary bool) string {
	if primary {
		return p.PrimaryDir()
	}
	return p.ProfileDir(name)
}

// ConfigJSON is the .claude.json of a profile (primary → ~/.claude.json).
func (p Paths) ConfigJSON(name string, primary bool) string {
	if primary {
		return p.PrimaryJSON()
	}
	return p.ProfileJSON(name)
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/paths/`

- [ ] **Step 5: Commit** — `git add internal/paths && git commit -m "feat(paths): filesystem layout"`

---

### Task 4: `internal/registry`

**Files:** Create `internal/registry/registry.go`, `internal/registry/registry_test.go`

- [ ] **Step 1: Failing tests**

```go
package registry

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingReturnsDefault(t *testing.T) {
	r, err := Load(filepath.Join(t.TempDir(), "csm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Primary != "principal" || r.WarnThreshold != 95 || r.PollSeconds != 30 || len(r.Profiles) != 0 {
		t.Fatalf("unexpected default: %+v", r)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "csm.json")
	r := Default()
	if err := r.Add("conta2"); err != nil {
		t.Fatal(err)
	}
	if err := Save(path, r); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm %v", info.Mode().Perm())
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Has("conta2") {
		t.Fatal("conta2 missing after reload")
	}
}

func TestAddRejects(t *testing.T) {
	r := Default()
	for _, bad := range []string{"", "Conta", "a b", "../x", "-x", "principal", strings.Repeat("a", 33)} {
		if err := r.Add(bad); err == nil {
			t.Errorf("Add(%q) should fail", bad)
		}
	}
	if err := r.Add("ok-1"); err != nil {
		t.Fatal(err)
	}
	if err := r.Add("ok-1"); err == nil {
		t.Error("duplicate must fail")
	}
}

func TestRemove(t *testing.T) {
	r := Default()
	_ = r.Add("a")
	_ = r.Add("b")
	if err := r.Remove("principal"); err == nil {
		t.Fatal("removing primary must fail")
	}
	if err := r.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if r.Has("a") || !r.Has("b") {
		t.Fatalf("got %v", r.Profiles)
	}
	if err := r.Remove("zzz"); err == nil {
		t.Fatal("removing unknown must fail")
	}
	if got := r.All(); len(got) != 2 || got[0] != "principal" || got[1] != "b" {
		t.Fatalf("All() = %v", got)
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/registry/` → `undefined: Load`

- [ ] **Step 3: Implement**

```go
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// Registry is the csm.json file listing profiles and settings.
type Registry struct {
	Version       int      `json:"version"`
	Primary       string   `json:"primary"`
	Profiles      []string `json:"profiles"`
	WarnThreshold float64  `json:"warnThreshold"`
	PollSeconds   int      `json:"pollSeconds"`
	ExtraShared   []string `json:"extraShared,omitempty"`
}

func Default() Registry {
	return Registry{Version: 1, Primary: "principal", Profiles: []string{}, WarnThreshold: 95, PollSeconds: 30}
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("nome inválido %q: use letras minúsculas, números e hífen (máx. 32)", name)
	}
	return nil
}

func Load(path string) (Registry, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Registry{}, err
	}
	r := Default()
	if err := json.Unmarshal(b, &r); err != nil {
		return Registry{}, fmt.Errorf("csm.json inválido: %w", err)
	}
	if r.Profiles == nil {
		r.Profiles = []string{}
	}
	return r, nil
}

func Save(path string, r Registry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (r Registry) IsPrimary(name string) bool { return name == r.Primary }

func (r Registry) Has(name string) bool {
	if r.IsPrimary(name) {
		return true
	}
	for _, p := range r.Profiles {
		if p == name {
			return true
		}
	}
	return false
}

// All returns the primary first, then extra profiles in registry order.
func (r Registry) All() []string { return append([]string{r.Primary}, r.Profiles...) }

func (r *Registry) Add(name string) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if r.Has(name) {
		return fmt.Errorf("perfil %q já existe", name)
	}
	r.Profiles = append(r.Profiles, name)
	return nil
}

func (r *Registry) Remove(name string) error {
	if r.IsPrimary(name) {
		return fmt.Errorf("o perfil principal %q não pode ser removido", name)
	}
	for i, p := range r.Profiles {
		if p == name {
			r.Profiles = append(r.Profiles[:i], r.Profiles[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("perfil %q não existe", name)
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/registry/`

- [ ] **Step 5: Commit** — `git add internal/registry && git commit -m "feat(registry): csm.json profiles registry"`

---

### Task 5: `internal/usage`

**Files:** Create `internal/usage/usage.go`, `internal/usage/usage_test.go`

- [ ] **Step 1: Failing tests**

```go
package usage

import (
	"reflect"
	"testing"
	"time"
)

const sample = `{"other":1,"cachedUsageUtilization":{"fetchedAtMs":1793987376862,"accountUuid":"x","utilization":{"five_hour":{"utilization":4,"resets_at":"2026-11-06T19:39:59.681197+00:00"},"seven_day":{"utilization":40,"resets_at":"2026-11-09T21:59:59.681224+00:00"},"extra_usage":{"is_enabled":false}}}}`

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseRealShape(t *testing.T) {
	u := Parse([]byte(sample))
	if !u.Known || u.FiveHour.Pct != 4 || u.SevenDay.Pct != 40 {
		t.Fatalf("%+v", u)
	}
	if !u.FiveHour.ResetsAt.Equal(mustTime("2026-11-06T19:39:59.681197Z")) {
		t.Fatalf("reset %v", u.FiveHour.ResetsAt)
	}
	if u.FetchedAt.UnixMilli() != 1793987376862 {
		t.Fatalf("fetched %v", u.FetchedAt)
	}
}

func TestParseUnknown(t *testing.T) {
	for _, in := range []string{``, `{}`, `not json`, `{"cachedUsageUtilization":{"utilization":{}}}`, `{"cachedUsageUtilization":null}`} {
		if Parse([]byte(in)).Known {
			t.Errorf("%q should be unknown", in)
		}
	}
}

func TestEffective(t *testing.T) {
	u := Parse([]byte(sample))
	if got := u.Effective(mustTime("2026-11-06T12:00:00Z")); got != 40 {
		t.Fatalf("got %v", got)
	}
	if got := u.Effective(mustTime("2026-11-10T00:00:00Z")); got != 0 {
		t.Fatalf("after resets got %v", got)
	}
	if (Usage{}).Effective(time.Now()) != -1 {
		t.Fatal("unknown must be -1")
	}
}

func mk(name string, pct float64, reset string) Candidate {
	return Candidate{Name: name, Usage: Usage{Known: true, FiveHour: Window{Pct: pct, ResetsAt: mustTime(reset)}}}
}

func TestRankAndNext(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{
		mk("principal", 97, "2026-11-06T15:00:00Z"),
		{Name: "semdado"},
		mk("conta2", 12, "2026-11-06T18:00:00Z"),
		mk("conta3", 12, "2026-11-06T18:00:00Z"),
	}
	r := Rank(c, now)
	names := []string{r[0].Name, r[1].Name, r[2].Name, r[3].Name}
	if want := []string{"conta2", "conta3", "principal", "semdado"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("got %v", names)
	}
	n, ok := Next(c, "principal", 95, now)
	if !ok || n.Name != "conta2" {
		t.Fatalf("got %v %v", n.Name, ok)
	}
	if _, ok := Next([]Candidate{c[0], c[1]}, "principal", 95, now); ok {
		t.Fatal("no candidate expected")
	}
}

func TestSoonestReset(t *testing.T) {
	now := mustTime("2026-11-06T12:00:00Z")
	c := []Candidate{mk("a", 99, "2026-11-06T15:00:00Z"), mk("b", 100, "2026-11-06T14:00:00Z"), {Name: "x"}}
	got, ok := SoonestReset(c, 95, now)
	if !ok || !got.Equal(mustTime("2026-11-06T14:00:00Z")) {
		t.Fatalf("got %v %v", got, ok)
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/usage/` → `undefined: Parse`

- [ ] **Step 3: Implement**

```go
// Package usage reads the usage cache Claude Code keeps in .claude.json
// (key cachedUsageUtilization; internal and undocumented, so every failure
// degrades to "unknown" instead of an error).
package usage

import (
	"encoding/json"
	"os"
	"sort"
	"time"
)

type Window struct {
	Pct      float64
	ResetsAt time.Time
}

type Usage struct {
	Known     bool
	FiveHour  Window
	SevenDay  Window
	FetchedAt time.Time
}

type rawWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}

type rawFile struct {
	Cached *struct {
		FetchedAtMs int64 `json:"fetchedAtMs"`
		Utilization struct {
			FiveHour *rawWindow `json:"five_hour"`
			SevenDay *rawWindow `json:"seven_day"`
		} `json:"utilization"`
	} `json:"cachedUsageUtilization"`
}

func Read(path string) Usage {
	b, err := os.ReadFile(path)
	if err != nil {
		return Usage{}
	}
	return Parse(b)
}

func Parse(b []byte) Usage {
	var f rawFile
	if json.Unmarshal(b, &f) != nil || f.Cached == nil {
		return Usage{}
	}
	fh, ok1 := toWindow(f.Cached.Utilization.FiveHour)
	sd, ok2 := toWindow(f.Cached.Utilization.SevenDay)
	if !ok1 && !ok2 {
		return Usage{}
	}
	return Usage{Known: true, FiveHour: fh, SevenDay: sd, FetchedAt: time.UnixMilli(f.Cached.FetchedAtMs)}
}

func toWindow(w *rawWindow) (Window, bool) {
	if w == nil || w.Utilization == nil {
		return Window{}, false
	}
	out := Window{Pct: *w.Utilization}
	if t, err := time.Parse(time.RFC3339Nano, w.ResetsAt); err == nil {
		out.ResetsAt = t
	}
	return out, true
}

// At is the window's usage at time now; a window whose reset passed is 0.
func (w Window) At(now time.Time) float64 {
	if !w.ResetsAt.IsZero() && now.After(w.ResetsAt) {
		return 0
	}
	return w.Pct
}

// Effective is the higher of both windows at now, or -1 when unknown.
func (u Usage) Effective(now time.Time) float64 {
	if !u.Known {
		return -1
	}
	a, b := u.FiveHour.At(now), u.SevenDay.At(now)
	if a > b {
		return a
	}
	return b
}

type Candidate struct {
	Name  string
	Usage Usage
}

// Rank sorts known usage ascending, unknown last; ties keep input order.
func Rank(c []Candidate, now time.Time) []Candidate {
	out := append([]Candidate(nil), c...)
	sort.SliceStable(out, func(i, j int) bool {
		ki, kj := out[i].Usage.Known, out[j].Usage.Known
		if ki != kj {
			return ki
		}
		return out[i].Usage.Effective(now) < out[j].Usage.Effective(now)
	})
	return out
}

// Next is the best known candidate other than current below threshold.
func Next(c []Candidate, current string, threshold float64, now time.Time) (Candidate, bool) {
	for _, cand := range Rank(c, now) {
		if cand.Name == current || !cand.Usage.Known {
			continue
		}
		if cand.Usage.Effective(now) < threshold {
			return cand, true
		}
	}
	return Candidate{}, false
}

// SoonestReset is when the first blocked account becomes usable again.
func SoonestReset(c []Candidate, threshold float64, now time.Time) (time.Time, bool) {
	var best time.Time
	for _, cand := range c {
		if !cand.Usage.Known {
			continue
		}
		var free time.Time
		for _, w := range []Window{cand.Usage.FiveHour, cand.Usage.SevenDay} {
			if w.At(now) >= threshold && w.ResetsAt.After(free) {
				free = w.ResetsAt
			}
		}
		if free.IsZero() {
			continue
		}
		if best.IsZero() || free.Before(best) {
			best = free
		}
	}
	return best, !best.IsZero()
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/usage/`

- [ ] **Step 5: Commit** — `git add internal/usage && git commit -m "feat(usage): parse usage cache and rank accounts"`

---

### Task 6: `internal/claudejson`

**Files:** Create `internal/claudejson/claudejson.go`, `internal/claudejson/claudejson_test.go`

- [ ] **Step 1: Failing tests**

```go
package claudejson

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readKeys(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCreateProfileCopiesOnlyAllowedKeys(t *testing.T) {
	d := t.TempDir()
	primary, dest := filepath.Join(d, "p.json"), filepath.Join(d, "d.json")
	write(t, primary, `{"mcpServers":{"ctx":{"command":"x"}},"projects":{"/a":{}},"oauthAccount":{"email":"e"},"userID":"u","cachedUsageUtilization":{}}`)
	if err := CreateProfile(primary, dest); err != nil {
		t.Fatal(err)
	}
	m := readKeys(t, dest)
	for _, k := range []string{"oauthAccount", "userID", "cachedUsageUtilization"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s must not be copied", k)
		}
	}
	for _, k := range []string{"mcpServers", "projects", "hasCompletedOnboarding"} {
		if _, ok := m[k]; !ok {
			t.Errorf("%s missing", k)
		}
	}
	info, _ := os.Stat(dest)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("perm %v", info.Mode().Perm())
	}
	if err := CreateProfile(primary, dest); err == nil {
		t.Error("second create must fail")
	}
}

func TestCreateProfileMissingPrimary(t *testing.T) {
	d := t.TempDir()
	dest := filepath.Join(d, "d.json")
	if err := CreateProfile(filepath.Join(d, "none.json"), dest); err != nil {
		t.Fatal(err)
	}
	if _, ok := readKeys(t, dest)["hasCompletedOnboarding"]; !ok {
		t.Fatal("hasCompletedOnboarding missing")
	}
}

func TestSyncMCPKeepsOtherKeys(t *testing.T) {
	d := t.TempDir()
	primary, dest := filepath.Join(d, "p.json"), filepath.Join(d, "d.json")
	write(t, primary, `{"mcpServers":{"new":{}}}`)
	write(t, dest, `{"mcpServers":{"old":{}},"oauthAccount":{"email":"e"}}`)
	if err := SyncMCP(primary, dest); err != nil {
		t.Fatal(err)
	}
	m := readKeys(t, dest)
	if s := string(m["mcpServers"]); !strings.Contains(s, "new") || strings.Contains(s, "old") {
		t.Fatalf("mcpServers = %s", s)
	}
	if _, ok := m["oauthAccount"]; !ok {
		t.Fatal("oauthAccount must be kept")
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/claudejson/` → `undefined: CreateProfile`

- [ ] **Step 3: Implement**

```go
// Package claudejson creates and updates a profile's .claude.json without
// ever copying account identity (oauthAccount, userID) or caches.
package claudejson

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

var copiedKeys = []string{"mcpServers", "projects"}

func readMap(path string) (map[string]json.RawMessage, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: JSON inválido: %w", path, err)
	}
	return m, nil
}

func writeMap(path string, m map[string]json.RawMessage) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".csm-tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CreateProfile writes dest with only the shareable keys of primary.
func CreateProfile(primary, dest string) error {
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("%s já existe", dest)
	}
	src, err := readMap(primary)
	if err != nil {
		return err
	}
	out := map[string]json.RawMessage{"hasCompletedOnboarding": json.RawMessage("true")}
	for _, k := range copiedKeys {
		if v, ok := src[k]; ok {
			out[k] = v
		}
	}
	return writeMap(dest, out)
}

// SyncMCP replaces mcpServers in dest with primary's, keeping other keys.
func SyncMCP(primary, dest string) error {
	src, err := readMap(primary)
	if err != nil {
		return err
	}
	dst, err := readMap(dest)
	if err != nil {
		return err
	}
	if v, ok := src["mcpServers"]; ok {
		dst["mcpServers"] = v
	} else {
		delete(dst, "mcpServers")
	}
	return writeMap(dest, dst)
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/claudejson/`

- [ ] **Step 5: Commit** — `git add internal/claudejson && git commit -m "feat(claudejson): create and sync profile .claude.json"`

---

### Task 7: `internal/credentials`

Apply any naming correction found in Task 1 to `KeychainService` and its test.

**Files:** Create `internal/credentials/credentials.go`, `internal/credentials/credentials_test.go`

- [ ] **Step 1: Failing tests**

```go
package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestKeychainService(t *testing.T) {
	if got := KeychainService("/x", true); got != "Claude Code-credentials" {
		t.Fatalf("primary: %q", got)
	}
	dir := "/Users/u/.claude-profiles/conta2"
	sum := sha256.Sum256([]byte(dir))
	want := "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
	if got := KeychainService(dir, false); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestKeychainNeverAsksForSecret(t *testing.T) {
	var calls [][]string
	k := Keychain{Run: func(a ...string) error { calls = append(calls, a); return nil }}
	if !k.LoggedIn("/d", false) {
		t.Fatal("expected logged in")
	}
	if err := k.Delete("/d", false); err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		for _, a := range c {
			if a == "-w" || a == "-g" {
				t.Fatalf("secret flag used: %v", c)
			}
		}
	}
	if last := calls[len(calls)-1]; last[0] != "delete-generic-password" {
		t.Fatalf("got %v", last)
	}
	if err := k.Delete("/d", true); err == nil {
		t.Fatal("deleting primary login must fail")
	}
}

func TestFileStore(t *testing.T) {
	d := t.TempDir()
	f := File{}
	if f.LoggedIn(d, false) {
		t.Fatal("should not be logged in")
	}
	if err := os.WriteFile(filepath.Join(d, ".credentials.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !f.LoggedIn(d, false) {
		t.Fatal("should be logged in")
	}
	if err := f.Delete(d, false); err != nil {
		t.Fatal(err)
	}
	if f.LoggedIn(d, false) {
		t.Fatal("should be logged out")
	}
	if err := f.Delete(d, false); err != nil {
		t.Fatal("second delete must be a no-op")
	}
	if err := f.Delete(d, true); err == nil {
		t.Fatal("deleting primary login must fail")
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/credentials/` → `undefined: KeychainService`

- [ ] **Step 3: Implement**

```go
// Package credentials checks whether a profile is logged in and removes a
// removed profile's login. It never reads, prints or copies a secret.
package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

var errPrimary = errors.New("recusado: o login do perfil principal nunca é removido")

type Store interface {
	LoggedIn(configDir string, primary bool) bool
	Delete(configDir string, primary bool) error
}

func ForOS() Store {
	if runtime.GOOS == "darwin" {
		return Keychain{Run: runSecurity}
	}
	return File{}
}

// KeychainService mirrors Claude Code's macOS Keychain item name: default
// dir → "Claude Code-credentials"; custom CLAUDE_CONFIG_DIR → suffix of the
// first 8 hex chars of sha256(dir). Verified in plan Task 1.
func KeychainService(configDir string, primary bool) string {
	const base = "Claude Code-credentials"
	if primary {
		return base
	}
	sum := sha256.Sum256([]byte(configDir))
	return base + "-" + hex.EncodeToString(sum[:])[:8]
}

type Keychain struct {
	Run func(args ...string) error
}

func runSecurity(args ...string) error {
	return exec.Command("security", args...).Run() // stdout/stderr discarded
}

// LoggedIn checks the item exists; -w/-g are never passed, so no secret is read.
func (k Keychain) LoggedIn(dir string, primary bool) bool {
	return k.Run("find-generic-password", "-s", KeychainService(dir, primary)) == nil
}

func (k Keychain) Delete(dir string, primary bool) error {
	if primary {
		return errPrimary
	}
	if !k.LoggedIn(dir, false) {
		return nil
	}
	return k.Run("delete-generic-password", "-s", KeychainService(dir, false))
}

// File is the Linux store: <config dir>/.credentials.json.
type File struct{}

func (File) path(dir string) string { return filepath.Join(dir, ".credentials.json") }

func (f File) LoggedIn(dir string, _ bool) bool {
	_, err := os.Stat(f.path(dir))
	return err == nil
}

func (f File) Delete(dir string, primary bool) error {
	if primary {
		return errPrimary
	}
	err := os.Remove(f.path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/credentials/`

- [ ] **Step 5: Commit** — `git add internal/credentials && git commit -m "feat(credentials): per-OS login presence and removal"`

---

### Task 8: `internal/profile`

**Files:** Create `internal/profile/profile.go`, `internal/profile/profile_test.go`

- [ ] **Step 1: Failing tests**

```go
package profile

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"claude-subscription-manager/internal/paths"
)

type fakeCreds struct{ deleted []string }

func (f *fakeCreds) LoggedIn(string, bool) bool { return false }
func (f *fakeCreds) Delete(dir string, _ bool) error {
	f.deleted = append(f.deleted, dir)
	return nil
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (Manager, *fakeCreds) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	p := paths.Paths{Home: home}
	must(t, os.MkdirAll(filepath.Join(p.PrimaryDir(), "projects", "-x"), 0o755))
	must(t, os.MkdirAll(filepath.Join(p.PrimaryDir(), "rules"), 0o755))
	must(t, os.MkdirAll(filepath.Join(p.PrimaryDir(), "get-shit-done"), 0o755))
	must(t, os.WriteFile(filepath.Join(p.PrimaryDir(), "CLAUDE.md"), []byte("hi"), 0o644))
	must(t, os.WriteFile(filepath.Join(p.PrimaryDir(), ".credentials.json"), []byte("{}"), 0o600))
	must(t, os.WriteFile(filepath.Join(p.PrimaryDir(), "projects", "-x", "s.jsonl"), []byte("{}"), 0o644))
	must(t, os.WriteFile(p.PrimaryJSON(), []byte(`{"mcpServers":{},"oauthAccount":{}}`), 0o600))
	fc := &fakeCreds{}
	return Manager{P: p, Creds: fc}, fc
}

func isLinkTo(t *testing.T, link, target string) bool {
	t.Helper()
	got, err := os.Readlink(link)
	return err == nil && got == target
}

func TestCreateLinksExistingEntriesOnly(t *testing.T) {
	m, _ := setup(t)
	must(t, m.Create("conta2", []string{"get-shit-done", ".credentials.json", "../x"}))
	dir := m.P.ProfileDir("conta2")
	for _, e := range []string{"CLAUDE.md", "rules", "projects", "get-shit-done"} {
		if !isLinkTo(t, filepath.Join(dir, e), filepath.Join(m.P.PrimaryDir(), e)) {
			t.Errorf("%s not linked", e)
		}
	}
	for _, e := range []string{"plugins", ".credentials.json"} {
		if _, err := os.Lstat(filepath.Join(dir, e)); err == nil {
			t.Errorf("%s must not exist in profile", e)
		}
	}
	info, err := os.Stat(dir)
	must(t, err)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("perm %v", info.Mode().Perm())
	}
	if _, err := os.Stat(m.P.ProfileJSON("conta2")); err != nil {
		t.Error(".claude.json not created")
	}
	if err := m.Create("conta2", nil); err == nil {
		t.Error("duplicate create must fail")
	}
	if err := m.Create("../evil", nil); err == nil {
		t.Error("bad name must fail")
	}
}

func TestLinkRepairsAndReportsConflicts(t *testing.T) {
	m, _ := setup(t)
	must(t, m.Create("conta2", nil))
	dir := m.P.ProfileDir("conta2")
	must(t, os.Remove(filepath.Join(dir, "CLAUDE.md")))
	must(t, os.Symlink("/nowhere", filepath.Join(dir, "CLAUDE.md")))
	must(t, os.Remove(filepath.Join(dir, "rules")))
	must(t, os.Mkdir(filepath.Join(dir, "rules"), 0o700))
	res, err := m.Link("conta2", nil)
	must(t, err)
	if !reflect.DeepEqual(res.Created, []string{"CLAUDE.md"}) || !reflect.DeepEqual(res.Conflicts, []string{"rules"}) {
		t.Fatalf("got %+v", res)
	}
}

func TestBroken(t *testing.T) {
	m, _ := setup(t)
	must(t, m.Create("conta2", nil))
	must(t, os.RemoveAll(filepath.Join(m.P.PrimaryDir(), "rules")))
	if got := m.Broken("conta2", nil); !reflect.DeepEqual(got, []string{"rules"}) {
		t.Fatalf("got %v", got)
	}
}

func TestDeleteKeepsPrimaryIntact(t *testing.T) {
	m, fc := setup(t)
	must(t, m.Create("conta2", nil))
	must(t, os.WriteFile(filepath.Join(m.P.ProfileDir("conta2"), "own.txt"), []byte("x"), 0o600))
	must(t, m.Delete("conta2"))
	if _, err := os.Lstat(m.P.ProfileDir("conta2")); err == nil {
		t.Fatal("profile dir still exists")
	}
	for _, f := range []string{"CLAUDE.md", "projects/-x/s.jsonl", "rules"} {
		if _, err := os.Stat(filepath.Join(m.P.PrimaryDir(), f)); err != nil {
			t.Errorf("primary %s was touched: %v", f, err)
		}
	}
	if !reflect.DeepEqual(fc.deleted, []string{m.P.ProfileDir("conta2")}) {
		t.Fatalf("creds deleted for %v", fc.deleted)
	}
}

func TestDeleteRefusesSymlinkedDirAndTraversal(t *testing.T) {
	m, _ := setup(t)
	outside := filepath.Join(m.P.Home, "outside")
	must(t, os.MkdirAll(outside, 0o755))
	must(t, os.MkdirAll(m.P.ProfilesRoot(), 0o700))
	must(t, os.Symlink(outside, m.P.ProfileDir("evil")))
	if err := m.Delete("evil"); err == nil {
		t.Fatal("symlinked profile dir must be refused")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("outside dir was removed")
	}
	if err := m.Delete("../outside"); err == nil {
		t.Fatal("traversal must be refused")
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/profile/` → `undefined: Manager`

- [ ] **Step 3: Implement**

```go
// Package profile creates, repairs and deletes extra-account config dirs.
package profile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"claude-subscription-manager/internal/claudejson"
	"claude-subscription-manager/internal/credentials"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
)

// SharedEntries are linked from each extra profile to the primary ~/.claude:
// config first, then session history. Credentials are never shared.
var SharedEntries = []string{
	"CLAUDE.md", "settings.json", "rules", "agents", "commands", "skills",
	"plugins", "hooks", "statusline-command.sh",
	"projects", "history.jsonl", "file-history", "plans", "tasks", "todos",
}

var neverShare = map[string]bool{".credentials.json": true, ".claude.json": true}

type Manager struct {
	P     paths.Paths
	Creds credentials.Store
}

type LinkResult struct {
	Created   []string
	Conflicts []string
}

func (m Manager) entries(extra []string) []string {
	out := append([]string{}, SharedEntries...)
	for _, e := range extra {
		if e == "" || e == "." || e == ".." || strings.ContainsAny(e, `/\`) || neverShare[e] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// Create makes the profile dir (0700), shared links and .claude.json.
// On failure the half-made dir is removed.
func (m Manager) Create(name string, extra []string) (err error) {
	if err := registry.ValidName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(m.P.ProfilesRoot(), 0o700); err != nil {
		return err
	}
	dir := m.P.ProfileDir(name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("a pasta %s já existe", dir)
		}
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	if _, err = m.Link(name, extra); err != nil {
		return err
	}
	return claudejson.CreateProfile(m.P.PrimaryJSON(), m.P.ProfileJSON(name))
}

// Link creates missing links, replaces wrong/broken links and reports real
// files sitting where a link should be (left untouched).
func (m Manager) Link(name string, extra []string) (LinkResult, error) {
	var res LinkResult
	dir := m.P.ProfileDir(name)
	for _, e := range m.entries(extra) {
		target := filepath.Join(m.P.PrimaryDir(), e)
		if _, err := os.Lstat(target); err != nil {
			continue
		}
		link := filepath.Join(dir, e)
		fi, err := os.Lstat(link)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return res, err
		case fi.Mode()&os.ModeSymlink != 0:
			if cur, _ := os.Readlink(link); cur == target {
				if _, err := os.Stat(link); err == nil {
					continue
				}
			}
			if err := os.Remove(link); err != nil {
				return res, err
			}
		default:
			res.Conflicts = append(res.Conflicts, e)
			continue
		}
		if err := os.Symlink(target, link); err != nil {
			return res, err
		}
		res.Created = append(res.Created, e)
	}
	return res, nil
}

// Broken lists shared links whose target no longer exists.
func (m Manager) Broken(name string, extra []string) []string {
	var out []string
	for _, e := range m.entries(extra) {
		link := filepath.Join(m.P.ProfileDir(name), e)
		fi, err := os.Lstat(link)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if _, err := os.Stat(link); err != nil {
			out = append(out, e)
		}
	}
	return out
}

// Delete removes the profile's login and dir. Links are unlinked, never
// followed, and only a real dir directly inside ~/.claude-profiles is removed.
func (m Manager) Delete(name string) error {
	if err := registry.ValidName(name); err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(m.P.ProfilesRoot())
	if err != nil {
		return err
	}
	dir := filepath.Join(root, name)
	if filepath.Dir(dir) != root {
		return fmt.Errorf("caminho fora de %s", root)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s não é uma pasta de perfil", dir)
	}
	if err := m.Creds.Delete(m.P.ProfileDir(name), false); err != nil {
		return fmt.Errorf("remover login: %w", err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.Type()&os.ModeSymlink != 0 {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(dir)
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/profile/`

- [ ] **Step 5: Commit** — `git add internal/profile && git commit -m "feat(profile): create, link, repair and safely delete profiles"`

---

### Task 9: `internal/notify`

**Files:** Create `internal/notify/notify.go`, `internal/notify/notify_test.go`

- [ ] **Step 1: Failing test**

```go
package notify

import "testing"

func TestQuote(t *testing.T) {
	if got := quote(`a "b" \c`); got != `"a \"b\" \\c"` {
		t.Fatalf("got %s", got)
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/notify/` → `undefined: quote`

- [ ] **Step 3: Implement**

```go
// Package notify shows a desktop notification; failures are ignored.
package notify

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

func Desktop(title, msg string) {
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf("display notification %s with title %s", quote(msg), quote(title))
		_ = exec.Command("osascript", "-e", script).Run()
	case "linux":
		if p, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(p, title, msg).Run()
		}
	}
}

// quote makes an AppleScript string literal.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test ./internal/notify/`

- [ ] **Step 5: Commit** — `git add internal/notify && git commit -m "feat(notify): desktop notifications"`

---

### Task 10: `internal/runner`

**Files:** Create `internal/runner/runner.go`, `internal/runner/runner_test.go`

- [ ] **Step 1: Failing tests**

```go
package runner

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
)

const fakeClaude = `#!/bin/sh
echo "${CLAUDE_CONFIG_DIR:-primary} $*" >> "$CSM_TEST_LOG"
if [ -n "$CSM_TEST_SLEEP" ]; then sleep "$CSM_TEST_SLEEP"; fi
if [ -z "$CLAUDE_CONFIG_DIR" ] && [ -n "$CSM_TEST_RAISE" ]; then cp "$CSM_TEST_RAISE" "$CSM_TEST_PRIMARY_JSON"; fi
exit 3
`

var now = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func usageJSON(pct float64) string {
	reset := now.Add(3 * time.Hour).Format(time.RFC3339)
	return fmt.Sprintf(`{"cachedUsageUtilization":{"fetchedAtMs":1,"utilization":{"five_hour":{"utilization":%v,"resets_at":%q},"seven_day":{"utilization":0,"resets_at":%q}}}}`, pct, reset, reset)
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTestRunner(t *testing.T) (Runner, string) {
	home := t.TempDir()
	p := paths.Paths{Home: home}
	reg := registry.Default()
	if err := reg.Add("conta2"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.ProfileDir("conta2"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "fakeclaude")
	if err := os.WriteFile(bin, []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(home, "log")
	t.Setenv("CSM_TEST_LOG", log)
	t.Setenv("CSM_TEST_PRIMARY_JSON", p.PrimaryJSON())
	t.Setenv("CSM_TEST_RAISE", "")
	t.Setenv("CSM_TEST_SLEEP", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "/must/be/removed")
	r := Runner{
		P: p, Reg: reg, ClaudeBin: bin,
		Notify: func(string, string) {},
		Prompt: func(string) bool { return true },
		Now:    func() time.Time { return now },
		Out:    io.Discard,
		Poll:   20 * time.Millisecond,
	}
	return r, log
}

func readLog(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		out = append(out, strings.TrimSpace(l))
	}
	return out
}

func TestAutoSwitchesAndContinues(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	var asked string
	r.Prompt = func(q string) bool { asked = q; return true }

	code, err := r.Auto([]string{"--model", "opus"})
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	want := []string{"primary --model opus", r.P.ProfileDir("conta2") + " --continue --model opus"}
	if got := readLog(t, log); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(asked, "conta2") {
		t.Fatalf("prompt %q", asked)
	}
}

func TestAutoStartsOnLowest(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(80))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(5))
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 || got[0] != r.P.ProfileDir("conta2") {
		t.Fatalf("got %q", got)
	}
}

func TestAutoDeclineStops(t *testing.T) {
	r, log := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(20))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	r.Prompt = func(string) bool { return false }
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if got := readLog(t, log); len(got) != 1 {
		t.Fatalf("got %q", got)
	}
}

func TestAutoNoCandidateShowsReset(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(10))
	writeFile(t, r.P.ProfileJSON("conta2"), usageJSON(99))
	raise := filepath.Join(r.P.Home, "raise.json")
	writeFile(t, raise, usageJSON(97))
	t.Setenv("CSM_TEST_RAISE", raise)
	var out bytes.Buffer
	r.Out = &out
	if _, err := r.Auto(nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Próximo reset") {
		t.Fatalf("out %q", out.String())
	}
}

func TestLaunchWarnsOnce(t *testing.T) {
	r, _ := newTestRunner(t)
	writeFile(t, r.P.PrimaryJSON(), usageJSON(97))
	t.Setenv("CSM_TEST_SLEEP", "0.3")
	var n int32
	r.Notify = func(string, string) { atomic.AddInt32(&n, 1) }
	if _, err := r.Launch("principal", nil); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&n); got != 1 {
		t.Fatalf("notified %d times", got)
	}
}

func TestLaunchUnknownProfile(t *testing.T) {
	r, _ := newTestRunner(t)
	if _, err := r.Launch("nope", nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestContinueArgs(t *testing.T) {
	cases := []struct{ in, want []string }{
		{nil, []string{"--continue"}},
		{[]string{"--model", "opus"}, []string{"--continue", "--model", "opus"}},
		{[]string{"-c", "--resume", "abc", "--model", "x"}, []string{"--continue", "--model", "x"}},
		{[]string{"--resume=abc", "-r"}, []string{"--continue"}},
	}
	for _, c := range cases {
		if got := ContinueArgs(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ContinueArgs(%q) = %q want %q", c.in, got, c.want)
		}
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./internal/runner/` → `undefined: Runner`

- [ ] **Step 3: Implement**

```go
// Package runner launches Claude Code on a profile, watches its usage and
// offers to continue the conversation on another account when it runs out.
package runner

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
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

// Auto opens the account with most remaining usage and, when it runs out,
// offers to continue the same conversation on the next best account.
func (r Runner) Auto(args []string) (int, error) {
	now := r.Now()
	ranked := usage.Rank(r.Candidates(), now)
	current := ranked[0].Name
	if !ranked[0].Usage.Known {
		fmt.Fprintf(r.Out, "csm: uso das contas desconhecido; abrindo %s sem troca automática confiável.\n", current)
	}
	for {
		code, err := r.Launch(current, args)
		if err != nil {
			return code, err
		}
		now = r.Now()
		cur := r.usageOf(current).Effective(now)
		if cur < r.Reg.WarnThreshold {
			return code, nil
		}
		cands := r.Candidates()
		next, ok := usage.Next(cands, current, r.Reg.WarnThreshold, now)
		if !ok {
			if t, ok := usage.SoonestReset(cands, r.Reg.WarnThreshold, now); ok {
				fmt.Fprintf(r.Out, "csm: todas as contas no limite. Próximo reset: %s\n", t.Local().Format("02/01 15:04"))
			} else {
				fmt.Fprintln(r.Out, "csm: nenhuma outra conta disponível.")
			}
			return code, nil
		}
		q := fmt.Sprintf("Conta %s em %.0f%%. Trocar para %s (%.0f%%) e continuar a conversa? [S/n] ",
			current, cur, next.Name, next.Usage.Effective(now))
		if !r.Prompt(q) {
			return code, nil
		}
		current = next.Name
		args = ContinueArgs(args)
	}
}

// ContinueArgs drops resume/continue flags and prepends --continue.
func ContinueArgs(args []string) []string {
	out := []string{"--continue"}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-c" || a == "--continue":
		case a == "-r" || a == "--resume":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		case strings.HasPrefix(a, "--resume="):
		default:
			out = append(out, a)
		}
	}
	return out
}
```

- [ ] **Step 4: Run, expect PASS** — `./scripts/go test -race ./internal/runner/`

- [ ] **Step 5: Commit** — `git add internal/runner && git commit -m "feat(runner): launch, usage watcher and auto-switch"`

---

### Task 11: CLI (`cmd/csm`)

**Files:** Replace `cmd/csm/main.go`; create `cmd/csm/main_test.go`

- [ ] **Step 1: Failing tests**

```go
package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/usage"
)

func TestSplitArgs(t *testing.T) {
	b, a := splitArgs([]string{"conta2", "--", "--model", "opus"})
	if !reflect.DeepEqual(b, []string{"conta2"}) || !reflect.DeepEqual(a, []string{"--model", "opus"}) {
		t.Fatalf("got %v %v", b, a)
	}
	b, a = splitArgs([]string{"conta2"})
	if !reflect.DeepEqual(b, []string{"conta2"}) || a != nil {
		t.Fatalf("got %v %v", b, a)
	}
}

func TestWriteStatus(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	rows := []statusRow{
		{Name: "principal", LoggedIn: true, Usage: usage.Usage{
			Known:     true,
			FiveHour:  usage.Window{Pct: 97, ResetsAt: now.Add(time.Hour)},
			SevenDay:  usage.Window{Pct: 40, ResetsAt: now.Add(-time.Hour)},
			FetchedAt: now.Add(-2 * time.Hour),
		}},
		{Name: "conta2", LoggedIn: false},
	}
	var buf bytes.Buffer
	writeStatus(&buf, rows, now, 95)
	out := buf.String()
	for _, want := range []string{"PERFIL", "principal", "97% !", "resetado", "há 2h", "conta2", "sem dados", "não"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
```

- [ ] **Step 2: Run, expect FAIL** — `./scripts/go test ./cmd/csm/` → `undefined: splitArgs`

- [ ] **Step 3: Implement `cmd/csm/main.go`**

```go
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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
  csm add <nome>              cria um perfil e abre o Claude para /login
  csm remove <nome> [--yes]   remove um perfil (pasta e login dele)
  csm list                    lista os perfis
  csm status                  uso de cada conta (5h / 7 dias)
  csm use <nome> [-- args]    abre o Claude nessa conta
  csm run [-- args]           abre na conta com mais limite e troca automaticamente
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
		code, err = a.status()
	case "use":
		code, err = a.use(rest)
	case "run":
		code, err = a.runAuto(rest)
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

func (a *app) runner() runner.Runner {
	return runner.Runner{P: a.p, Reg: a.reg, ClaudeBin: "claude", Notify: notify.Desktop,
		Prompt: func(q string) bool { return a.ask(q, true) }, Now: time.Now, Out: a.errw}
}

// splitArgs separates csm args from Claude args after "--".
func splitArgs(args []string) (before, after []string) {
	for i, x := range args {
		if x == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func (a *app) add(args []string) (int, error) {
	if len(args) != 1 {
		return 2, errors.New("uso: csm add <nome>")
	}
	name := args[0]
	if err := a.reg.Add(name); err != nil {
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
		if a.reg.IsPrimary(n) {
			fmt.Fprintf(a.out, "%s (principal)\n", n)
		} else {
			fmt.Fprintln(a.out, n)
		}
	}
	return 0, nil
}

type statusRow struct {
	Name     string
	LoggedIn bool
	Usage    usage.Usage
}

func (a *app) status() (int, error) {
	var rows []statusRow
	for _, n := range a.reg.All() {
		prim := a.reg.IsPrimary(n)
		rows = append(rows, statusRow{
			Name:     n,
			LoggedIn: a.mgr.Creds.LoggedIn(a.p.ConfigDir(n, prim), prim),
			Usage:    usage.Read(a.p.ConfigJSON(n, prim)),
		})
	}
	writeStatus(a.out, rows, time.Now(), a.reg.WarnThreshold)
	return 0, nil
}

func writeStatus(w io.Writer, rows []statusRow, now time.Time, threshold float64) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PERFIL\tLOGIN\t5H\tRESET 5H\t7D\tRESET 7D\tATUALIZADO")
	for _, r := range rows {
		login := "não"
		if r.LoggedIn {
			login = "sim"
		}
		if !r.Usage.Known {
			fmt.Fprintf(tw, "%s\t%s\t?\t-\t?\t-\tsem dados\n", r.Name, login)
			continue
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, login,
			pct(r.Usage.FiveHour, now, threshold), when(r.Usage.FiveHour.ResetsAt, now),
			pct(r.Usage.SevenDay, now, threshold), when(r.Usage.SevenDay.ResetsAt, now),
			ago(r.Usage.FetchedAt, now))
	}
	tw.Flush()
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
	before, after := splitArgs(args)
	if len(before) != 1 {
		return 2, errors.New("uso: csm use <nome> [-- args do claude]")
	}
	return a.runner().Launch(before[0], after)
}

func (a *app) runAuto(args []string) (int, error) {
	before, after := splitArgs(args)
	if len(before) != 0 {
		return 2, errors.New("uso: csm run [-- args do claude]")
	}
	return a.runner().Auto(after)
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
	if problems > 0 {
		return 1, nil
	}
	return 0, nil
}
```

- [ ] **Step 4: Run all tests + vet**

Run: `./scripts/go vet ./... && ./scripts/go test -race ./...`
Expected: all packages `ok`.

- [ ] **Step 5: Smoke test in a fake HOME (never the real one)**

```bash
./scripts/go build -o build/csm ./cmd/csm
T=$(mktemp -d); mkdir -p "$T/.claude/rules"; echo '{}' > "$T/.claude.json"
HOME="$T" ./build/csm list
printf 'n\n' | HOME="$T" ./build/csm add teste
HOME="$T" ./build/csm status
ls -la "$T/.claude-profiles/teste"
HOME="$T" ./build/csm remove teste --yes
HOME="$T" ./build/csm list
rm -rf "$T"
```
Expected: `principal (principal)`; profile created; status shows both rows; `rules -> $T/.claude/rules`; removed; list shows only principal.

- [ ] **Step 6: Commit** — `git add cmd/csm && git commit -m "feat(cli): csm commands"`

---

### Task 12: Distribution — install script, CI, release, README

**Files:** Create `install.sh`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `README.md`

- [ ] **Step 1: `install.sh`**

```sh
#!/bin/sh
# Instala o csm (claude-subscription-manager) em ~/.local/bin.
set -eu
REPO="${CSM_REPO:-OWNER/claude-subscription-manager}"
BIN_DIR="${CSM_BIN_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in darwin|linux) ;; *) echo "csm: sistema não suportado: $os" >&2; exit 1 ;; esac
arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) echo "csm: arquitetura não suportada: $arch" >&2; exit 1 ;; esac

asset="csm_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/latest/download"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Baixando $asset..."
curl -fsSL "$base/$asset" -o "$tmp/$asset"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"
expected=$(grep " $asset\$" "$tmp/checksums.txt" | awk '{print $1}')
[ -n "$expected" ] || { echo "csm: checksum não encontrado para $asset" >&2; exit 1; }
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$asset" | awk '{print $1}')
else
  actual=$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')
fi
[ "$expected" = "$actual" ] || { echo "csm: checksum inválido, instalação abortada" >&2; exit 1; }

tar -xzf "$tmp/$asset" -C "$tmp"
mkdir -p "$BIN_DIR"
install -m 0755 "$tmp/csm" "$BIN_DIR/csm"
echo "csm instalado em $BIN_DIR/csm"
case ":$PATH:" in *":$BIN_DIR:"*) ;; *) echo "Adicione ao PATH: export PATH=\"$BIN_DIR:\$PATH\"" ;; esac
```
`OWNER` is replaced in Task 14 (publish) once the user picks the GitHub account; `CSM_REPO` overrides it meanwhile.

- [ ] **Step 2: `.github/workflows/ci.yml`**

```yaml
name: ci
on:
  push:
    branches: [main]
  pull_request:
jobs:
  test:
    strategy:
      matrix:
        os: [ubuntu-latest, macos-latest]
    runs-on: ${{ matrix.os }}
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: go vet ./...
      - run: go test -race ./...
```

- [ ] **Step 3: `.github/workflows/release.yml`**

```yaml
name: release
on:
  push:
    tags: ["v*"]
permissions:
  contents: write
jobs:
  release:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: go test ./...
      - name: build
        run: |
          mkdir -p dist
          for target in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
            os=${target%/*}; arch=${target#*/}
            out="build/$os-$arch"
            mkdir -p "$out"
            CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
              -ldflags "-s -w -X main.version=${GITHUB_REF_NAME}" -o "$out/csm" ./cmd/csm
            tar -C "$out" -czf "dist/csm_${os}_${arch}.tar.gz" csm
          done
          (cd dist && sha256sum *.tar.gz > checksums.txt)
      - name: publish
        env:
          GH_TOKEN: ${{ github.token }}
        run: gh release create "$GITHUB_REF_NAME" dist/* --generate-notes
```

- [ ] **Step 4: `README.md`**

````markdown
# csm — claude-subscription-manager

Use várias assinaturas do Claude Code na mesma máquina. Cada conta fica logada
no seu próprio perfil; configurações (CLAUDE.md, rules, plugins, hooks, skills…)
e sessões são compartilhadas. Quando uma conta chega no limite, o `csm` avisa e,
ao sair, continua a mesma conversa na conta com mais limite.

macOS e Linux.

## Instalar

```sh
curl -fsSL https://raw.githubusercontent.com/OWNER/claude-subscription-manager/main/install.sh | sh
```

## Uso

```sh
csm add conta2        # cria o perfil e abre o Claude para /login
csm status            # uso 5h / 7 dias de cada conta
csm run               # abre na conta com mais limite; troca ao acabar
csm use conta2        # abre direto numa conta
csm remove conta2     # remove o perfil e o login dele
csm sync              # recria links e copia MCP servers do principal
csm doctor            # diagnóstico
```

Argumentos para o Claude vão depois de `--`: `csm run -- --model opus`.

## Como funciona

- Conta principal: seu `~/.claude` atual, nunca alterado.
- Outras contas: `~/.claude-profiles/<nome>`, aberto com `CLAUDE_CONFIG_DIR`.
- Compartilhado por link simbólico: CLAUDE.md, settings.json, rules, agents,
  commands, skills, plugins, hooks, statusline, projects (sessões), history,
  file-history, plans, tasks, todos. Pastas extras: `extraShared` em
  `~/.claude-profiles/csm.json`.
- Separado por conta: login, `.claude.json` (MCP servers copiados na criação),
  caches.
- Uso lido do cache interno do Claude Code (`cachedUsageUtilization`). Se o
  formato mudar, o `csm` avisa e continua funcionando no modo manual.

## Segurança

O `csm` nunca lê, mostra ou copia tokens. `remove` só apaga dentro de
`~/.claude-profiles`, desfaz links sem seguir o destino e recusa o perfil principal.

## Desenvolvimento

```sh
./scripts/go test ./...     # baixa o Go para .tools/ na primeira vez
./scripts/go build -o build/csm ./cmd/csm
```
````

- [ ] **Step 5: Lint install script and commit**

Run: `sh -n install.sh && echo ok` → `ok`
```bash
chmod +x install.sh
git add install.sh .github README.md
git commit -m "build: install script, CI and release workflows, README"
```

---

### Task 13: Local install + real E2E (with user)

- [ ] **Step 1: Build and install locally**

```bash
./scripts/go build -ldflags "-X main.version=v0.1.0-local" -o build/csm ./cmd/csm
install -m 0755 build/csm ~/.local/bin/csm
csm version
```
Expected: `v0.1.0-local`.

- [ ] **Step 2: Share this user's extra dir**

Create `~/.claude-profiles/csm.json` before adding profiles:
```json
{
  "version": 1,
  "primary": "principal",
  "profiles": [],
  "warnThreshold": 95,
  "pollSeconds": 30,
  "extraShared": ["get-shit-done", "gsd-file-manifest.json", "package.json"]
}
```

- [ ] **Step 3: User adds second account**

User runs `csm add conta2` → `/login` with account 2 → `/exit`.
Then: `csm doctor` (all ok except possibly "dados de uso" for conta2 until used) and `csm status`.

- [ ] **Step 4: Verify primary untouched**

`claude` → `/status` shows account 1 without login prompt.

- [ ] **Step 5: Verify sharing**

`csm use conta2` → check CLAUDE.md rules active, `/mcp` lists servers, `--resume` lists primary's sessions.

- [ ] **Step 6: Verify `csm run`**

`csm run` opens on lowest-usage account (compare with `csm status`).

---

### Task 14: Publish (ONLY after explicit user approval)

Outward-facing: creates a public repo. Ask the user first: GitHub account, public vs private.

- [ ] **Step 1:** Replace `OWNER` in `install.sh` and `README.md` with the chosen account; commit.
- [ ] **Step 2:** `gh repo create <owner>/claude-subscription-manager --public --source . --push`
- [ ] **Step 3:** `git tag v0.1.0 && git push origin v0.1.0` → release workflow publishes binaries.
- [ ] **Step 4:** Verify on a clean shell: `curl -fsSL https://raw.githubusercontent.com/<owner>/claude-subscription-manager/main/install.sh | CSM_BIN_DIR="$(mktemp -d)" sh`.
