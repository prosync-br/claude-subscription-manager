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
