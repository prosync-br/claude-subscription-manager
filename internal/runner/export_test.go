package runner

import (
	"path/filepath"
	"testing"
)

func TestLimitHit(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "m.json")
	if LimitHit(marker) {
		t.Fatal("missing marker is not a limit")
	}
	writeFile(t, marker, `{"hook_event_name":"StopFailure","session_id":"x","transcript_path":""}`)
	if !LimitHit(marker) {
		t.Fatal("StopFailure is a limit")
	}
	if s, err := HookSettings(marker); err != nil || s == "" {
		t.Fatalf("%q %v", s, err)
	}
}
