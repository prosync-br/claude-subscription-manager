package delegate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatsAppendReadSummary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "stats.jsonl")
	for _, s := range []Stat{
		{At: testNow, Task: "t1", Account: "principal", Role: "executor", ContextMode: true, CostUSD: 0.02, Usage: Usage{Input: 100}},
		{At: testNow, Task: "t1", Account: "conta2", Role: "validador", ContextMode: true, CostUSD: 0.01, Usage: Usage{Input: 50}},
		{At: testNow, Task: "t2", Account: "principal", Role: "executor", ContextMode: false, CostUSD: 0.05, Usage: Usage{Input: 400}},
	} {
		if err := AppendStat(path, s); err != nil {
			t.Fatal(err)
		}
	}
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0); err == nil {
		f.WriteString("quebrada\n")
		f.Close()
	}
	stats := ReadStats(path)
	if len(stats) != 3 {
		t.Fatalf("%d stats", len(stats))
	}
	sum := StatsSummary(stats)
	row := func(prefix string) []string {
		for _, l := range strings.Split(sum, "\n") {
			if strings.HasPrefix(l, prefix) {
				return strings.Fields(strings.TrimPrefix(l, prefix))
			}
		}
		t.Fatalf("no row %q in\n%s", prefix, sum)
		return nil
	}
	if r := row("com context-mode"); r[0] != "1" || r[1] != "150" || r[5] != "$0.03" {
		t.Fatalf("com: %q", r)
	}
	if r := row("sem context-mode"); r[0] != "1" || r[1] != "400" {
		t.Fatalf("sem: %q", r)
	}
	if r := row("principal"); r[0] != "2" || r[1] != "500" {
		t.Fatalf("principal: %q", r)
	}
	if StatsSummary(nil) != "Sem delegações registradas ainda.\n" {
		t.Fatal("empty summary")
	}
}
