package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/registry"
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

func TestParseAddArgs(t *testing.T) {
	cases := []struct {
		in       []string
		name     string
		rotation bool
		ok       bool
	}{
		{[]string{"adm"}, "adm", true, true},
		{[]string{"adm", "--sem-rodizio"}, "adm", false, true},
		{[]string{"--sem-rodizio", "adm"}, "adm", false, true},
		{nil, "", false, false},
		{[]string{"--sem-rodizio"}, "", false, false},
		{[]string{"a", "b"}, "", false, false},
		{[]string{"adm", "--x"}, "", false, false},
	}
	for _, c := range cases {
		name, rot, ok := parseAddArgs(c.in)
		if ok != c.ok || (ok && (name != c.name || rot != c.rotation)) {
			t.Errorf("parseAddArgs(%q) = %q %v %v", c.in, name, rot, ok)
		}
	}
}

func TestRotationCommand(t *testing.T) {
	dir := t.TempDir()
	a := &app{p: paths.Paths{Home: dir}, reg: registry.Default(), out: &bytes.Buffer{}}
	if err := a.reg.Add("adm"); err != nil {
		t.Fatal(err)
	}
	if code, err := a.rotation([]string{"adm", "off"}); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	saved, err := registry.Load(a.p.Registry())
	if err != nil {
		t.Fatal(err)
	}
	if saved.Rotates("adm") {
		t.Fatal("flag not saved")
	}
	buf := &bytes.Buffer{}
	a.out = buf
	if _, err := a.rotation([]string{"adm"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "off") {
		t.Fatalf("out %q", buf.String())
	}
	for _, bad := range [][]string{nil, {"adm", "talvez"}, {"zzz", "on"}, {"a", "b", "c"}} {
		if code, err := a.rotation(bad); err == nil || code == 0 {
			t.Errorf("rotation(%q) should fail", bad)
		}
	}
}

func TestListMarksNoRotation(t *testing.T) {
	buf := &bytes.Buffer{}
	a := &app{reg: registry.Default(), out: buf}
	_ = a.reg.Add("adm")
	_ = a.reg.Add("conta2")
	_ = a.reg.SetRotation("adm", false)
	if _, err := a.list(); err != nil {
		t.Fatal(err)
	}
	want := "principal (principal)\nadm (sem rodízio)\nconta2\n"
	if buf.String() != want {
		t.Fatalf("got %q", buf.String())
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
		{Name: "conta2", LoggedIn: false, NoRotation: true},
	}
	var buf bytes.Buffer
	writeStatus(&buf, rows, now, 95)
	out := buf.String()
	for _, want := range []string{"PERFIL", "principal", "97% !", "resetado", "há 2h", "conta2", "sem dados", "não", "RODÍZIO"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
