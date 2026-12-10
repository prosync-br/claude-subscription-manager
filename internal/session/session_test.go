package session

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

const (
	idA = "11111111-1111-4111-8111-111111111111"
	idB = "22222222-2222-4222-8222-222222222222"
)

func TestNewIDIsValidAndUnique(t *testing.T) {
	a, b := NewID(), NewID()
	if !IsID(a) || !IsID(b) || a == b {
		t.Fatalf("got %q %q", a, b)
	}
	if IsID("nope") || IsID("fix-login") {
		t.Fatal("non-UUID accepted")
	}
}

func TestProjectDir(t *testing.T) {
	got := ProjectDir("/p", "/Users/a/.claude-profiles/.refresh")
	if want := "/p/-Users-a--claude-profiles--refresh"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func touch(t *testing.T, dir, id string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func TestLatestAndChangedSince(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	touch(t, dir, idA, base)
	touch(t, dir, idB, base.Add(10*time.Minute))
	touch(t, dir, "not-a-session", base.Add(20*time.Minute))
	if id, ok := Latest(dir); !ok || id != idB {
		t.Fatalf("latest %q %v", id, ok)
	}
	if got := ChangedSince(dir, base.Add(5*time.Minute)); !reflect.DeepEqual(got, []string{idB}) {
		t.Fatalf("changed %v", got)
	}
	if _, ok := Latest(filepath.Join(dir, "missing")); ok {
		t.Fatal("missing dir must report no session")
	}
	if !Exists(dir, idA) || Exists(dir, NewID()) {
		t.Fatal("Exists wrong")
	}
}

func TestPlanFirst(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, idA, time.Now().Add(-time.Hour))
	touch(t, dir, idB, time.Now())

	p := PlanFirst([]string{"--model", "opus"}, dir)
	if !IsID(p.ID) || !reflect.DeepEqual(p.Args, []string{"--session-id", p.ID, "--model", "opus"}) {
		t.Fatalf("new: %+v", p)
	}

	cases := []struct {
		in       []string
		wantID   string
		wantArgs []string
	}{
		{[]string{"-c", "--model", "x"}, idB, []string{"--resume", idB, "--model", "x"}},
		{[]string{"--resume", idA}, idA, []string{"--resume", idA}},
		{[]string{"--resume=" + idA}, idA, []string{"--resume", idA}},
		{[]string{"--session-id", idA}, idA, []string{"--session-id", idA}},
		{[]string{"--resume"}, "", []string{"--resume"}},
		{[]string{"-r", "fix-login"}, "", []string{"--resume", "fix-login"}},
		{[]string{"--resume", idA, "--fork-session"}, "", []string{"--resume", idA, "--fork-session"}},
	}
	for _, c := range cases {
		p := PlanFirst(c.in, dir)
		if p.ID != c.wantID || !reflect.DeepEqual(p.Args, c.wantArgs) {
			t.Errorf("PlanFirst(%q) = %+v, want id %q args %q", c.in, p, c.wantID, c.wantArgs)
		}
	}

	if p := PlanFirst([]string{"--continue"}, filepath.Join(dir, "empty")); p.ID != "" || !reflect.DeepEqual(p.Args, []string{"--continue"}) {
		t.Fatalf("continue without sessions: %+v", p)
	}
	if p := PlanFirst([]string{"--resume", idA, "--fork-session", "--model", "x"}, dir); !reflect.DeepEqual(p.Rest, []string{"--model", "x"}) {
		t.Fatalf("rest must drop selection and fork flags: %q", p.Rest)
	}
}

func TestNextArgs(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, idA, time.Now())
	if got := NextArgs(dir, idA, []string{"--model", "x"}); !reflect.DeepEqual(got, []string{"--resume", idA, "--model", "x"}) {
		t.Fatalf("existing: %q", got)
	}
	if got := NextArgs(dir, idB, nil); !reflect.DeepEqual(got, []string{"--session-id", idB}) {
		t.Fatalf("never written: %q", got)
	}
	if got := NextArgs(dir, "", []string{"--model", "x"}); !reflect.DeepEqual(got, []string{"--resume", "--model", "x"}) {
		t.Fatalf("unknown: %q", got)
	}
}

func TestSetOwnerAppendsRecord(t *testing.T) {
	dir := t.TempDir()
	id := "11111111-1111-4111-8111-111111111111"
	if err := SetOwner(dir, id, "acc", "org"); err != nil { // no transcript: no-op
		t.Fatal(err)
	}
	if Exists(dir, id) {
		t.Fatal("created a transcript")
	}
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetOwner(dir, id, "acc", "org"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	want := "{\"type\":\"user\"}\n" + `{"accountUuid":"acc","organizationUuid":"org","sessionId":"` + id + `","type":"session-owner","via":"login"}` + "\n"
	if string(b) != want {
		t.Fatalf("got %q", b)
	}
}
