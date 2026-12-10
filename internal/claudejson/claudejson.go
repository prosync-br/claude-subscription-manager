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

const trustKey = "hasTrustDialogAccepted"

func trusted(m map[string]json.RawMessage, folder string) bool {
	var f struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	b, err := json.Marshal(m)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return false
	}
	return f.Projects[folder][trustKey] == true
}

// CopyTrust marks folder as trusted in dest when src already trusts it, so
// resuming on another account doesn't stop at Claude Code's trust dialog. It
// changes nothing else, and doesn't write when there is nothing to do.
func CopyTrust(src, dest, folder string) error {
	from, err := readMap(src)
	if err != nil {
		return err
	}
	to, err := readMap(dest)
	if err != nil {
		return err
	}
	if !trusted(from, folder) || trusted(to, folder) {
		return nil
	}
	projects := map[string]json.RawMessage{}
	if raw, ok := to["projects"]; ok {
		if err := json.Unmarshal(raw, &projects); err != nil {
			return err
		}
	}
	entry := map[string]json.RawMessage{}
	if raw, ok := projects[folder]; ok {
		if err := json.Unmarshal(raw, &entry); err != nil {
			return err
		}
	}
	entry[trustKey] = json.RawMessage("true")
	if projects[folder], err = json.Marshal(entry); err != nil {
		return err
	}
	if to["projects"], err = json.Marshal(projects); err != nil {
		return err
	}
	return writeMap(dest, to)
}

// Account is the account and organization logged in to a .claude.json
// (oauthAccount); both are "" when there is no login there.
func Account(path string) (account, org string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var f struct {
		OAuth *struct {
			Account string `json:"accountUuid"`
			Org     string `json:"organizationUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(b, &f) != nil || f.OAuth == nil {
		return "", ""
	}
	return f.OAuth.Account, f.OAuth.Org
}
