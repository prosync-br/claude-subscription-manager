package delegate

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCallParsesStructuredOutputAndOrdersArgs(t *testing.T) {
	f := newFixture(t)
	f.reply(1, workerOK)
	c := caller{Bin: f.bin, Dir: f.repo, MarkerDir: f.r.P.LimitDir(), Env: f.r.Env}
	res, err := c.call("conta2", "faça", []string{"--session-id", "abc"}, []string{"Read"}, []string{"Edit"})
	if err != nil || res.Limited {
		t.Fatalf("%+v %v", res, err)
	}
	var w workerOut
	if err := json.Unmarshal(res.Data, &w); err != nil || w.Summary != "criei b.txt" {
		t.Fatalf("%+v %v", w, err)
	}
	if res.Usage.Input != 100 || res.Usage.CacheWrite != 7 || res.CostUSD != 0.01 {
		t.Fatalf("%+v", res)
	}
	// The prompt goes through stdin: not in ps for other users to read, and
	// no per-argument size limit (128 KiB on Linux) for big diffs.
	call := f.calls()[0]
	if !strings.HasPrefix(call, f.acct("conta2")+"|-p --session-id abc --output-format json --settings ") ||
		!strings.HasSuffix(call, "--allowedTools Read --disallowedTools Edit |faça") {
		t.Fatalf("%q", call)
	}
}

func TestCallReportsLimit(t *testing.T) {
	f := newFixture(t)
	f.limit(1)
	c := caller{Bin: f.bin, Dir: f.repo, MarkerDir: f.r.P.LimitDir(), Env: f.r.Env}
	if res, err := c.call("principal", "faça", nil, nil, nil); err != nil || !res.Limited {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestStructuredFallsBackToResultText(t *testing.T) {
	r := cliResult{Result: "```json\n{\"aprovado\":true,\"problemas\":[]}\n```"}
	if got := string(structured(r)); got != `{"aprovado":true,"problemas":[]}` {
		t.Fatalf("%q", got)
	}
	if structured(cliResult{Result: "não sei"}) != nil {
		t.Fatal("prose is not structured output")
	}
}
