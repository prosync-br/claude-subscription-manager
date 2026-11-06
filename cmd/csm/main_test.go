package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/usage"
)

func TestClaudeArgs(t *testing.T) {
	cases := []struct{ in, want []string }{
		{nil, nil},
		{[]string{"--dsp"}, []string{"--dangerously-skip-permissions"}},
		{[]string{"--dsp", "--continue"}, []string{"--dangerously-skip-permissions", "--continue"}},
		{[]string{"--model", "opus", "--", "--dsp"}, []string{"--model", "opus", "--dangerously-skip-permissions"}},
	}
	for _, c := range cases {
		if got := claudeArgs(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("claudeArgs(%q) = %q want %q", c.in, got, c.want)
		}
	}
}

func TestWriteStatus(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	rows := []statusRow{
		{Name: "principal", LoggedIn: true, Usage: usage.Usage{
			Known:     true,
			FiveHour:  usage.Window{Pct: 97, ResetsAt: now.Add(time.Hour)},
			SevenDay:  usage.Window{Pct: 40, ResetsAt: now.Add(-time.Hour)},
			FetchedAt: now.Add(-2 * time.Hour),
		}},
		{Name: "conta2", LoggedIn: false},
	}
	var buf bytes.Buffer
	writeStatus(&buf, rows, now, 95)
	out := buf.String()
	for _, want := range []string{"PERFIL", "principal", "97% !", "resetado", "há 2h", "conta2", "sem dados", "não"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
