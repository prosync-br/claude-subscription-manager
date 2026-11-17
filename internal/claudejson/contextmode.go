package claudejson

import (
	"encoding/json"
	"path/filepath"
	"strings"
)

// CMState is whether context-mode is set up for an account.
type CMState int

const (
	CMUnknown CMState = iota // a file csm reads could not be parsed
	CMAbsent
	CMPresent
)

const cmName = "context-mode"

// ContextMode looks for context-mode as an enabled plugin (shared by every
// account through the primary's plugins folder and settings.json) or as an
// MCP server in the account's .claude.json (user level or this folder's
// project entry) or in the folder's .mcp.json; how is "plugin" or "mcp".
// These are Claude Code's internal files: a parse error means unknown, never
// a failure.
func ContextMode(primaryDir, configJSON, cwd string) (how string, state CMState) {
	broken := false
	read := func(path string) map[string]json.RawMessage {
		m, err := readMap(path)
		if err != nil {
			broken = true
		}
		return m
	}
	var plugins, enabled map[string]json.RawMessage
	_ = json.Unmarshal(read(filepath.Join(primaryDir, "plugins", "installed_plugins.json"))["plugins"], &plugins)
	_ = json.Unmarshal(read(filepath.Join(primaryDir, "settings.json"))["enabledPlugins"], &enabled)
	for k := range plugins {
		if strings.HasPrefix(k, cmName+"@") && string(enabled[k]) == "true" {
			return "plugin", CMPresent
		}
	}
	cfg := read(configJSON)
	var projects map[string]map[string]json.RawMessage
	_ = json.Unmarshal(cfg["projects"], &projects)
	if hasKey(cfg["mcpServers"], cmName) || hasKey(projects[cwd]["mcpServers"], cmName) ||
		hasKey(read(filepath.Join(cwd, ".mcp.json"))["mcpServers"], cmName) {
		return "mcp", CMPresent
	}
	if broken {
		return "", CMUnknown
	}
	return "", CMAbsent
}

func hasKey(raw json.RawMessage, key string) bool {
	var m map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &m) == nil && m[key] != nil
}
