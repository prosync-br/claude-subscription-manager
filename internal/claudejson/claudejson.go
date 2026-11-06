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
