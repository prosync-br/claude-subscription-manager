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
		{p.RefreshDir(), "/h/.claude-profiles/.refresh"},
	}
	for _, c := range cases {
		if c[0] != c[1] {
			t.Errorf("got %q want %q", c[0], c[1])
		}
	}
}

func TestDelegarPaths(t *testing.T) {
	p := Paths{Home: "/h"}
	if p.DelegarDir() != "/h/.claude-profiles/.delegar" || p.RunsDir() != "/h/.claude-profiles/.delegar/runs" ||
		p.StatsPath() != "/h/.claude-profiles/.delegar/stats.jsonl" {
		t.Fatalf("%s %s %s", p.DelegarDir(), p.RunsDir(), p.StatsPath())
	}
}
