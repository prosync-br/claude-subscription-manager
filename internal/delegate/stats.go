package delegate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// Stat is one claude call of a delegation. It never holds the task text.
type Stat struct {
	At          time.Time `json:"at"`
	Task        string    `json:"task"`
	Account     string    `json:"account"`
	Role        string    `json:"role"`
	Round       int       `json:"round"`
	ContextMode bool      `json:"contextMode"`
	Seconds     float64   `json:"seconds"`
	CostUSD     float64   `json:"costUsd"`
	Usage       Usage     `json:"usage"`
}

func AppendStat(path string, s Stat) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// ReadStats reads every valid line; a missing file or broken line is skipped.
func ReadStats(path string) []Stat {
	b, _ := os.ReadFile(path)
	var out []Stat
	for _, l := range strings.Split(string(b), "\n") {
		var s Stat
		if json.Unmarshal([]byte(l), &s) == nil && s.Task != "" {
			out = append(out, s)
		}
	}
	return out
}

type agg struct {
	tasks map[string]bool
	calls int
	cost  float64
	u     Usage
}

func (a *agg) add(s Stat) {
	if a.tasks == nil {
		a.tasks = map[string]bool{}
	}
	a.tasks[s.Task] = true
	a.calls++
	a.cost += s.CostUSD
	a.u.Input += s.Usage.Input
	a.u.Output += s.Usage.Output
	a.u.CacheRead += s.Usage.CacheRead
	a.u.CacheWrite += s.Usage.CacheWrite
}

// StatsSummary averages tokens and cost per delegation, with and without
// context-mode, then totals per account.
func StatsSummary(stats []Stat) string {
	if len(stats) == 0 {
		return "Sem delegações registradas ainda.\n"
	}
	byCM := map[bool]*agg{}
	byAccount := map[string]*agg{}
	for _, s := range stats {
		if byCM[s.ContextMode] == nil {
			byCM[s.ContextMode] = &agg{}
		}
		if byAccount[s.Account] == nil {
			byAccount[s.Account] = &agg{}
		}
		byCM[s.ContextMode].add(s)
		byAccount[s.Account].add(s)
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MÉDIA POR DELEGAÇÃO\tDELEGAÇÕES\tENTRADA\tSAÍDA\tCACHE LIDO\tCACHE ESCRITO\tCUSTO")
	for _, cm := range []bool{true, false} {
		a := byCM[cm]
		if a == nil {
			continue
		}
		label := "sem context-mode"
		if cm {
			label = "com context-mode"
		}
		n := len(a.tasks)
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t$%.2f\n", label, n,
			a.u.Input/n, a.u.Output/n, a.u.CacheRead/n, a.u.CacheWrite/n, a.cost/float64(n))
	}
	fmt.Fprintln(tw, "\t\t\t\t\t\t")
	fmt.Fprintln(tw, "POR CONTA\tCHAMADAS\tENTRADA\tSAÍDA\tCACHE LIDO\tCACHE ESCRITO\tCUSTO")
	names := make([]string, 0, len(byAccount))
	for n := range byAccount {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		a := byAccount[n]
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t$%.2f\n", n, a.calls, a.u.Input, a.u.Output, a.u.CacheRead, a.u.CacheWrite, a.cost)
	}
	tw.Flush()
	return b.String()
}
