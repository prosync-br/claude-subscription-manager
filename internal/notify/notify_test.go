package notify

import (
	"strings"
	"testing"
)

func TestQuote(t *testing.T) {
	if got := quote(`a "b" \c`); got != `"a \"b\" \\c"` {
		t.Fatalf("got %s", got)
	}
}

func TestNotifierArgs(t *testing.T) {
	got := strings.Join(notifierArgs("T", "M", "proj", "dev.warp.Warp-Stable", 42), " ")
	want := "-title T -message M -sound Glass -group csm-42 -subtitle proj -activate dev.warp.Warp-Stable"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if got := strings.Join(notifierArgs("T", "M", "", "", 1), " "); got != "-title T -message M -sound Glass -group csm-1" {
		t.Fatalf("got %q", got)
	}
}
