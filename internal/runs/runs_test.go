package runs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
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
	lock, err := s.Hold("a")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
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
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "echo oi; sleep 0.2"}, os.Environ(), t.TempDir(), s.LogPath("x"), nil)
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
	lock, err := s.Hold("x")
	if err != nil {
		t.Fatal(err)
	}
	pid, exited, err := Spawn("/bin/sh", []string{"-c", "sleep 30 & wait"}, os.Environ(), t.TempDir(), s.LogPath("x"), lock)
	lock.Close()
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
	for _, id := range []string{"vivo", "morto", "feito"} {
		if err := s.Create(Meta{ID: id, State: Running}); err != nil {
			t.Fatal(err)
		}
	}
	lock, err := s.Hold("vivo")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	cases := []struct {
		m    Meta
		want bool
	}{
		{Meta{ID: "vivo", State: Running}, false},
		{Meta{ID: "morto", State: Running, PID: os.Getpid()}, true}, // a live pid is not the run
		{Meta{ID: "feito", State: Done}, true},
	}
	for _, c := range cases {
		if got := s.Ready(c.m); got != c.want {
			t.Errorf("%+v: got %v", c.m, got)
		}
	}
}

func TestLiveFollowsTheRunLock(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	if s.Live("x") || s.Live("nada") {
		t.Fatal("live before anyone holds the lock")
	}
	lock, err := s.Hold("x")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Live("x") {
		t.Fatal("not live while the lock is held")
	}
	lock.Close()
	if s.Live("x") {
		t.Fatal("still live after the lock was released")
	}
}

// The spawned process keeps the lock the parent took, so the run counts as
// live from before it starts until it ends, whoever else dies.
func TestSpawnedProcessKeepsTheLock(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	lock, err := s.Hold("x")
	if err != nil {
		t.Fatal(err)
	}
	_, exited, err := Spawn("/bin/sh", []string{"-c", "sleep 0.3"}, os.Environ(), t.TempDir(), s.LogPath("x"), lock)
	lock.Close() // the parent's copy; the child still holds the lock
	if err != nil {
		t.Fatal(err)
	}
	if !s.Live("x") {
		t.Fatal("not live while the child runs")
	}
	<-exited
	if s.Live("x") {
		t.Fatal("still live after the child ended")
	}
}

func TestWaitWithoutChannelEndsWhenTheLockFrees(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	lock, err := s.Hold("x")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		lock.Close()
	}()
	m, err := s.Wait("x", nil, 5*time.Millisecond)
	if err != nil || m.State != Running {
		t.Fatalf("%+v %v", m, err)
	}
}

// A run that died without saying so keeps "running" and an old pid, which
// another process may own by now: cancelling it must signal nobody.
func TestCancelSignalsOnlyALiveRun(t *testing.T) {
	var sent []int
	kill = func(pid int, sig syscall.Signal) error { sent = append(sent, pid); return nil }
	defer func() { kill = syscall.Kill }()
	s := Store{Dir: t.TempDir()}
	if err := s.Create(Meta{ID: "morto", State: Running, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel("morto"); err != nil {
		t.Fatal(err)
	}
	// Live but its pid not recorded yet: kill(-0) would hit csm's own group.
	if err := s.Create(Meta{ID: "nascendo", State: Running}); err != nil {
		t.Fatal(err)
	}
	lock, err := s.Hold("nascendo")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := s.Cancel("nascendo"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 {
		t.Fatalf("signalled %v", sent)
	}
	for _, id := range []string{"morto", "nascendo"} {
		if m, _ := s.Load(id); m.State != Cancelled {
			t.Fatalf("%s: state %q", id, m.State)
		}
	}
}

// Cleanup removes the run's own folder, whatever its meta.json says.
func TestCleanupRemovesByFolderName(t *testing.T) {
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "runs")}
	old := t0.Add(-10 * 24 * time.Hour)
	for _, m := range []Meta{{ID: "x", State: Delivered, StartedAt: old}, {ID: "w", State: Cancelled, StartedAt: old},
		{ID: "y", State: Running, StartedAt: old}} {
		if err := s.Create(m); err != nil {
			t.Fatal(err)
		}
	}
	fora := filepath.Join(root, "fora")
	if err := os.MkdirAll(fora, 0o700); err != nil {
		t.Fatal(err)
	}
	for id, did := range map[string]string{"x": "../fora", "w": ""} {
		b := `{"did":"` + did + `","state":"` + map[string]string{"x": Delivered, "w": Cancelled}[id] + `","startedAt":"` + old.Format(time.RFC3339) + `"}`
		if err := os.WriteFile(s.MetaPath(id), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.Cleanup(t0, 7*24*time.Hour)
	if _, err := os.Stat(fora); err != nil {
		t.Fatal("removed a folder outside runs")
	}
	if got := ids(s.List()); !reflect.DeepEqual(got, []string{"y"}) {
		t.Fatalf("after cleanup %v", got)
	}
}

func TestIDsArePlainNames(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "runs")}
	for _, id := range []string{"", ".", "..", "../x", "a/b"} {
		if err := s.Create(Meta{ID: id, State: Running}); err == nil {
			t.Errorf("create %q", id)
		}
		if _, err := s.Load(id); err == nil {
			t.Errorf("load %q", id)
		}
	}
}

// Reports carry model text: whoever prints them in a terminal must not get
// escape sequences (OSC 52 writes the clipboard, CSI moves the cursor) or
// bidi overrides that make text read differently.
func TestResultStripsTerminalControls(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	for _, id := range []string{"r", "l"} {
		if err := s.Create(Meta{ID: id, State: Done}); err != nil {
			t.Fatal(err)
		}
	}
	dirty := "ok\tção 🙂\x1b]52;c;ZWNobyBoaQ==\x07\x1b[2Jfim\u202e\u2066x\x9b\u009b31m\x7f\r\n"
	if err := os.WriteFile(s.ReportPath("r"), []byte(dirty), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Result(Meta{ID: "r"}); got != "ok\tção 🙂]52;c;ZWNobyBoaQ==[2Jfimx31m\n" {
		t.Fatalf("report %q", got)
	}
	if err := os.WriteFile(s.LogPath("l"), []byte(dirty), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Result(Meta{ID: "l"}); strings.ContainsAny(got, "\x1b\x07\u009b\x7f\r\u202e\u2066") || !utf8.ValidString(got) {
		t.Fatalf("log tail %q", got)
	}
}

// The lock is taken before the run shows up: no one ever sees a "running" run
// that isn't live yet (and reads it as a run that died).
func TestHoldBeforeCreate(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "runs")}
	lock, err := s.Hold("x")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if l := s.List(); len(l) != 0 {
		t.Fatalf("visible before Create: %+v", l)
	}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	if l := s.List(); len(l) != 1 || s.Ready(l[0]) {
		t.Fatalf("%+v", l)
	}
}

// A run's id is its folder: Load and Update never follow the id inside
// meta.json somewhere else.
func TestUpdateWritesTheRunsOwnFolder(t *testing.T) {
	root := t.TempDir()
	s := Store{Dir: filepath.Join(root, "runs")}
	if err := s.Create(Meta{ID: "x", State: Running}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "fora"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.MetaPath("x"), []byte(`{"did":"../fora","state":"running"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Load("x"); err != nil || m.ID != "x" {
		t.Fatalf("%+v %v", m, err)
	}
	if err := s.Update("x", func(m *Meta) { m.State = Done }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "fora", "meta.json")); err == nil {
		t.Fatal("wrote outside the run's folder")
	}
	if m, _ := s.Load("x"); m.State != Done {
		t.Fatalf("state %q", m.State)
	}
}
