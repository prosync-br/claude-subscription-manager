package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/profile"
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
	writeStatus(&buf, rows, now, 95, false)
	out := buf.String()
	for _, want := range []string{"PERFIL", "principal", "97% !", "resetado", "há 2h", "conta2", "sem dados", "não", "RODÍZIO"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestModeCommand(t *testing.T) {
	dir := t.TempDir()
	out := &bytes.Buffer{}
	a := &app{p: paths.Paths{Home: dir}, reg: registry.Default(), out: out}
	if code, err := a.mode([]string{"balancear"}); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	got, err := registry.Load(a.p.Registry())
	if err != nil || got.ModeOrDefault() != registry.ModeBalance {
		t.Fatalf("saved %+v err %v", got, err)
	}
	if code, _ := a.mode([]string{"turbo"}); code != 2 {
		t.Fatalf("turbo code %d", code)
	}
	if code, _ := a.mode([]string{"a", "b"}); code != 2 {
		t.Fatalf("two args code %d", code)
	}
	if !strings.Contains(out.String(), "modo: balancear") {
		t.Fatalf("out %q", out.String())
	}
}

func TestRunMode(t *testing.T) {
	mode, rest := runMode([]string{"--balancear", "--model", "opus"})
	if mode != registry.ModeBalance || !reflect.DeepEqual(rest, []string{"--model", "opus"}) {
		t.Fatalf("%q %q", mode, rest)
	}
	mode, rest = runMode([]string{"--rodizio"})
	if mode != registry.ModeRotation || len(rest) != 0 {
		t.Fatalf("%q %q", mode, rest)
	}
	mode, rest = runMode([]string{"--continue"})
	if mode != "" || !reflect.DeepEqual(rest, []string{"--continue"}) {
		t.Fatalf("%q %q", mode, rest)
	}
}

func TestModeLine(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	mk := func(name string, five, seven float64, weekly time.Duration) usage.Candidate {
		return usage.Candidate{Name: name, Usage: usage.Usage{Known: true,
			FiveHour: usage.Window{Pct: five}, SevenDay: usage.Window{Pct: seven, ResetsAt: now.Add(weekly)}}}
	}
	c := []usage.Candidate{mk("principal", 10, 0, 144*time.Hour), mk("conta2", 90, 50, 24*time.Hour)}
	reg := registry.Default()
	if got := modeLine(reg, c, now); got != "Modo: rodizio. Ordem agora: conta2, principal" {
		t.Fatalf("rodizio: %q", got)
	}
	reg.Mode = registry.ModeBalance
	if got := modeLine(reg, c, now); got != "Modo: balancear. Ordem agora: principal, conta2" {
		t.Fatalf("balancear: %q", got)
	}
	if got := modeLine(reg, nil, now); got != "Modo: balancear. Ordem agora: nenhuma conta disponível" {
		t.Fatalf("empty: %q", got)
	}
}

func TestWriteStatusMarksUnpaidAndSharedAccounts(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	u := func(acc string, inactive bool) usage.Usage {
		return usage.Usage{Known: true, Account: acc, Inactive: inactive,
			FiveHour: usage.Window{Pct: 4, ResetsAt: now.Add(time.Hour)}, FetchedAt: now}
	}
	rows := []statusRow{
		{Name: "principal", LoggedIn: true, Usage: u("acc-a", false)},
		{Name: "conta2", LoggedIn: true, Usage: u("acc-b", true)},
		{Name: "conta3", LoggedIn: true, Usage: u("acc-c", false)},
		{Name: "claudeADM", LoggedIn: true, Usage: u("acc-c", false)},
	}
	markShared(rows)
	var plain, color bytes.Buffer
	writeStatus(&plain, rows, now, 95, false)
	writeStatus(&color, rows, now, 95, true)
	out := plain.String()
	for _, want := range []string{
		"! conta2: assinatura inativa",
		"! conta3 e claudeADM estão logados na mesma conta",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "mesma conta") != 1 {
		t.Errorf("shared-account note repeated:\n%s", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("escape codes without color:\n%q", out)
	}
	lines := strings.Split(color.String(), "\n")
	if !strings.HasPrefix(lines[2], "\x1b[9;2mconta2 ") || strings.Contains(lines[1]+lines[3], "\x1b") {
		t.Errorf("only conta2 should be struck through:\n%q", lines[:4])
	}
	if !strings.Contains(lines[2], "não") {
		t.Errorf("unpaid account should show rotation off: %q", lines[2])
	}
	// Alignment: the struck row keeps the same column positions.
	if strings.Index(lines[2], "sim") != strings.Index(lines[3], "sim")+len("\x1b[9;2m") {
		t.Errorf("columns shifted:\n%s\n%s", lines[2], lines[3])
	}
}

type fakeCreds map[string]bool

func (f fakeCreds) LoggedIn(dir string, _ bool) bool { return f[dir] }
func (f fakeCreds) Delete(string, bool) error        { return nil }

func TestTrocar(t *testing.T) {
	dir := t.TempDir()
	p := paths.Paths{Home: dir}
	a := &app{p: p, reg: registry.Default(), out: &bytes.Buffer{}, errw: &bytes.Buffer{}}
	if err := a.reg.Add("adm"); err != nil {
		t.Fatal(err)
	}
	a.mgr = profile.Manager{P: p, Creds: fakeCreds{p.ConfigDir("adm", false): true}}
	file := filepath.Join(dir, "pedido.trocar")

	t.Setenv("CSM_SWITCH", "")
	t.Setenv("CSM_PROFILE", "")
	if _, err := a.trocar([]string{"adm"}); err == nil || !strings.Contains(err.Error(), "não foi aberto pelo csm") {
		t.Fatalf("outside csm: err = %v", err)
	}

	t.Setenv("CSM_SWITCH", file)
	t.Setenv("CSM_PROFILE", "principal")
	if code, err := a.trocar([]string{"adm"}); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "adm" {
		t.Fatalf("request file = %q %v", b, err)
	}

	_ = os.Remove(file)
	if _, err := a.trocar([]string{"principal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("same account must not write a request")
	}
}
