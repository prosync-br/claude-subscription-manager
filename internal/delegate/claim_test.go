package delegate

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func testClaims(t *testing.T) Claims {
	return Claims{File: filepath.Join(t.TempDir(), "claims.json"), Poll: 5 * time.Millisecond,
		Live: func(run string) bool { return run != "" && run != "morto" }}
}

func TestOverlaps(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{".", "src", true}, {"src", ".", true}, {"src", "src", true},
		{"src", "src/a", true}, {"src/a", "src", true},
		{"src", "srcx", false}, {"a", "b", false},
	}
	for _, c := range cases {
		if got := overlaps(c.a, c.b); got != c.want {
			t.Errorf("overlaps(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestNormalizeAndWithin(t *testing.T) {
	if got := normalize([]string{" ./src/ ", "", "lib"}); !reflect.DeepEqual(got, []string{"src", "lib"}) {
		t.Fatalf("%q", got)
	}
	if got := normalize(nil); !reflect.DeepEqual(got, []string{"."}) {
		t.Fatalf("%q", got)
	}
	if !within("src/a.go", []string{"src"}) || within("srcx/a.go", []string{"src"}) || !within("x", nil) {
		t.Fatal("within")
	}
}

func TestTakeWholeFolderWaitsForRelease(t *testing.T) {
	c := testClaims(t)
	release, err := c.Take("r1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan string, 1)
	got := make(chan struct{})
	go func() {
		r2, err := c.Take("r2", []string{"a"}, func(p string) { waited <- p })
		if err == nil {
			r2()
		}
		close(got)
	}()
	if p := <-waited; p != "a" {
		t.Fatalf("waited on %q", p)
	}
	select {
	case <-got:
		t.Fatal("took a claim that overlaps the whole folder")
	case <-time.After(30 * time.Millisecond):
	}
	release()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		t.Fatal("never got the claim after release")
	}
}

func TestTakeDistinctPathsTogether(t *testing.T) {
	c := testClaims(t)
	if _, err := c.Take("r1", []string{"a"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Take("r2", []string{"b"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := c.Others("r1"); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("others %q", got)
	}
}

// A claim is live while its run is (the run's lock, not a pid that may be
// reused); claims from before runs had locks only name a pid and are dropped.
func TestDeadClaimIsDropped(t *testing.T) {
	c := testClaims(t)
	if err := os.WriteFile(c.File, []byte(`[{"run":"morto","paths":["."]},{"pid":999,"paths":["."]}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.Take("r1", nil, nil); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("dead claim blocked")
	}
}
