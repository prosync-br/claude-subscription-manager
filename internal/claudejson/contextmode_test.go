package claudejson

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCM(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestContextModePlugin(t *testing.T) {
	dir := t.TempDir()
	prim := filepath.Join(dir, ".claude")
	writeCM(t, filepath.Join(prim, "plugins", "installed_plugins.json"),
		`{"version":2,"plugins":{"context-mode@claude-context-mode":[{}],"other@x":[{}]}}`)
	writeCM(t, filepath.Join(prim, "settings.json"), `{"enabledPlugins":{"context-mode@claude-context-mode":true}}`)
	if how, st := ContextMode(prim, filepath.Join(dir, "none.json"), dir); how != "plugin" || st != CMPresent {
		t.Fatalf("%q %v", how, st)
	}
	writeCM(t, filepath.Join(prim, "settings.json"), `{"enabledPlugins":{"context-mode@claude-context-mode":false}}`)
	if _, st := ContextMode(prim, filepath.Join(dir, "none.json"), dir); st != CMAbsent {
		t.Fatalf("disabled plugin: %v", st)
	}
}

func TestContextModeMCP(t *testing.T) {
	cases := map[string]func(dir, cfg, cwd string){
		"user": func(dir, cfg, cwd string) { writeCM(t, cfg, `{"mcpServers":{"context-mode":{}}}`) },
		"project": func(dir, cfg, cwd string) {
			writeCM(t, cfg, `{"projects":{"`+cwd+`":{"mcpServers":{"context-mode":{}}}}}`)
		},
		"mcp.json": func(dir, cfg, cwd string) {
			writeCM(t, filepath.Join(cwd, ".mcp.json"), `{"mcpServers":{"context-mode":{}}}`)
		},
	}
	for name, setup := range cases {
		dir := t.TempDir()
		cfg, cwd := filepath.Join(dir, "cfg.json"), filepath.Join(dir, "proj")
		setup(dir, cfg, cwd)
		if how, st := ContextMode(filepath.Join(dir, ".claude"), cfg, cwd); how != "mcp" || st != CMPresent {
			t.Errorf("%s: %q %v", name, how, st)
		}
	}
}

func TestContextModeAbsentAndUnknown(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "cfg.json")
	writeCM(t, cfg, `{"mcpServers":{"other":{}}}`)
	if _, st := ContextMode(filepath.Join(dir, ".claude"), cfg, dir); st != CMAbsent {
		t.Fatalf("absent: %v", st)
	}
	writeCM(t, cfg, `{`)
	if _, st := ContextMode(filepath.Join(dir, ".claude"), cfg, dir); st != CMUnknown {
		t.Fatalf("broken: %v", st)
	}
}
