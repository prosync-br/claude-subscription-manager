package runs

import (
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func ids(ms []Meta) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return out
}

func TestStoreLifecycle(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, m := range []Meta{
		{ID: "b", Session: "s1", Cwd: "/p", State: Done, StartedAt: t0.Add(time.Minute)},
		{ID: "a", Session: "s1", Cwd: "/p", State: Running, PID: os.Getpid(), StartedAt: t0},
		{ID: "c", Session: "s2", Cwd: "/q", State: Delivered, StartedAt: t0.Add(-10 * 24 * time.Hour)},
	} {
		if err := s.Create(m); err != nil {
			t.Fatal(err)
		}
	}
	if got := ids(s.List()); !reflect.DeepEqual(got, []string{"c", "a", "b"}) {
		t.Fatalf("list %v", got)
	}
	if got := ids(s.Pending("s1")); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("pending %v", got)
	}
	if got := ids(s.Pending("")); len(got) != 0 {
		t.Fatalf("pending without session %v", got)
	}
	if got := ids(s.Running("/p")); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("running %v", got)
	}
	if err := s.Update("b", func(m *Meta) { m.State = Delivered }); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.Pending("s1")); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("pending after delivery %v", got)
	}
	s.Cleanup(t0, 7*24*time.Hour)
	if got := ids(s.List()); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("after cleanup %v", got)
	}
	info, err := os.Stat(s.MetaPath("a"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("meta perm %v %v", info, err)
	}
	if _, err := s.Load("nada"); err == nil {
		t.Fatal("missing run must fail")
	}
}

func TestResultFallsBackToLog(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	m := Meta{ID: "x", State: Running}
	if err := s.Create(m); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.LogPath("x"), []byte("linha1\nboom\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, code := s.Result(m); code != 1 || !strings.Contains(text, "ERRO") || !strings.Contains(text, "boom") {
		t.Fatalf("%d %q", code, text)
	}
	if err := WriteFile(s.ReportPath("x"), []byte("csm delegar: APROVADO\n")); err != nil {
		t.Fatal(err)
	}
	if text, code := s.Result(m); code != 0 || text != "csm delegar: APROVADO\n" {
		t.Fatalf("%d %q", code, text)
	}
}

func TestSpawnDetachesAndWaitSeesExit(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "echo oi; sleep 0.2"}, os.Environ(), t.TempDir(), s.LogPath("x"))
	if err != nil {
		t.Fatal(err)
	}
	if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
		t.Fatalf("pgid %d err %v, want own group %d", pgid, err, pid)
	}
	m, err := s.Wait("x", exited, 10*time.Millisecond)
	if err != nil || m.State != Running { // the script never marked itself done
		t.Fatalf("%+v %v", m, err)
	}
	if text, _ := s.Result(m); !strings.Contains(text, "oi") {
		t.Fatalf("log not captured: %q", text)
	}
}

func TestWaitReturnsWhenDone(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = s.Update("x", func(m *Meta) { m.State, m.ExitCode = Done, 1 })
	}()
	m, err := s.Wait("x", make(chan struct{}), 5*time.Millisecond)
	if err != nil || m.State != Done || m.ExitCode != 1 {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestCancelStopsTheGroup(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "sleep 30 & wait"}, os.Environ(), t.TempDir(), s.LogPath("x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update("x", func(m *Meta) { m.PID = pid }); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel("x"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after cancel")
	}
	if m, _ := s.Load("x"); m.State != Cancelled {
		t.Fatalf("state %q", m.State)
	}
	if err := s.Cancel("x"); err == nil {
		t.Fatal("second cancel must fail")
	}
}

func TestReady(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "true"}, os.Environ(), t.TempDir(), s.Dir+"/log")
	if err != nil {
		t.Fatal(err)
	}
	<-exited
	cases := []struct {
		m    Meta
		want bool
	}{
		{Meta{State: Running}, false},
		{Meta{State: Running, PID: os.Getpid()}, false},
		{Meta{State: Running, PID: pid}, true},
		{Meta{State: Done}, true},
	}
	for _, c := range cases {
		if got := s.Ready(c.m); got != c.want {
			t.Errorf("%+v: got %v", c.m, got)
		}
	}
}
