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
