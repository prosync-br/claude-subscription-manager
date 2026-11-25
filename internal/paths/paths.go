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

func (p Paths) PrimaryDir() string            { return filepath.Join(p.Home, ".claude") }
func (p Paths) PrimaryJSON() string           { return filepath.Join(p.Home, ".claude.json") }
func (p Paths) ProfilesRoot() string          { return filepath.Join(p.Home, ".claude-profiles") }
func (p Paths) Registry() string              { return filepath.Join(p.ProfilesRoot(), "csm.json") }
func (p Paths) ProfileDir(name string) string { return filepath.Join(p.ProfilesRoot(), name) }
func (p Paths) ProfileJSON(name string) string {
	return filepath.Join(p.ProfileDir(name), ".claude.json")
}

// RefreshDir is the neutral working dir used for background /usage refreshes
// (a dot name, so it can never collide with a profile name).
func (p Paths) RefreshDir() string { return filepath.Join(p.ProfilesRoot(), ".refresh") }

// LimitDir holds the files Claude's limit hook writes for a running csm
// (a dot name, so it can never collide with a profile name).
func (p Paths) LimitDir() string { return filepath.Join(p.ProfilesRoot(), ".limit") }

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

// DelegarDir holds csm delegar's runs, claims and stats (a dot name, so it
// can never collide with a profile name).
func (p Paths) DelegarDir() string { return filepath.Join(p.ProfilesRoot(), ".delegar") }

func (p Paths) RunsDir() string   { return filepath.Join(p.DelegarDir(), "runs") }
func (p Paths) StatsPath() string { return filepath.Join(p.DelegarDir(), "stats.jsonl") }

// WarnDir records which near-limit warnings were already shown, so several
// sessions on one account warn once.
func (p Paths) WarnDir() string { return filepath.Join(p.ProfilesRoot(), ".avisos") }
