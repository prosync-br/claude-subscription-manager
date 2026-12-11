package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Registry is the csm.json file listing profiles and settings.
type Registry struct {
	Version       int      `json:"version"`
	Primary       string   `json:"primary"`
	Profiles      []string `json:"profiles"`
	WarnThreshold float64  `json:"warnThreshold"`
	PollSeconds   int      `json:"pollSeconds"`
	ExtraShared   []string `json:"extraShared,omitempty"`
	// NoRotation lists profiles only opened by csm use: csm run never picks
	// them and no other account switches to them.
	NoRotation []string `json:"noRotation,omitempty"`
	// Mode is how csm run picks accounts: ModeRotation (default) or ModeBalance.
	Mode string `json:"mode,omitempty"`
	// BrakePct: csm delegar only gives work to accounts whose 5h window is below it.
	BrakePct float64 `json:"brakePct,omitempty"`
	// RequireContextMode: csm delegar refuses to run without context-mode (nil → true).
	RequireContextMode *bool `json:"requireContextMode,omitempty"`
	// AllowUnsafeDelegation lets csm delegar take --dsp and rules that allow
	// any command even when the Claude calling it asks for permission.
	AllowUnsafeDelegation bool `json:"allowUnsafeDelegation,omitempty"`
}

func Default() Registry {
	return Registry{Version: 1, Primary: "principal", Profiles: []string{}, WarnThreshold: 95, PollSeconds: 30}
}

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,31}$`)

func ValidName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("nome inválido %q: use letras, números e hífen (máx. 32)", name)
	}
	return nil
}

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
	if r.Mode != "" {
		if err := ValidMode(r.Mode); err != nil {
			return Registry{}, fmt.Errorf("csm.json inválido: %w", err)
		}
	}
	// Names become folders under ~/.claude-profiles.
	for _, n := range r.All() {
		if err := ValidName(n); err != nil {
			return Registry{}, fmt.Errorf("csm.json inválido: %w", err)
		}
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
	// Case-insensitive: macOS disks would put both names in the same folder.
	for _, p := range r.All() {
		if strings.EqualFold(p, name) {
			return fmt.Errorf("perfil %q já existe", p)
		}
	}
	r.Profiles = append(r.Profiles, name)
	return nil
}

// Rotates reports whether csm may pick the profile on its own.
func (r Registry) Rotates(name string) bool { return !slices.Contains(r.NoRotation, name) }

// SetRotation turns the profile's rotation flag on or off.
func (r *Registry) SetRotation(name string, on bool) error {
	if !r.Has(name) {
		return fmt.Errorf("perfil %q não existe", name)
	}
	r.clearNoRotation(name)
	if !on {
		r.NoRotation = append(r.NoRotation, name)
	}
	return nil
}

func (r *Registry) clearNoRotation(name string) {
	r.NoRotation = slices.DeleteFunc(r.NoRotation, func(p string) bool { return p == name })
}

func (r *Registry) Remove(name string) error {
	if r.IsPrimary(name) {
		return fmt.Errorf("o perfil principal %q não pode ser removido", name)
	}
	for i, p := range r.Profiles {
		if p == name {
			r.Profiles = append(r.Profiles[:i], r.Profiles[i+1:]...)
			r.clearNoRotation(name)
			return nil
		}
	}
	return fmt.Errorf("perfil %q não existe", name)
}
