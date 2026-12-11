package main

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"claude-subscription-manager/internal/claudejson"
	"claude-subscription-manager/internal/fakeclaude"
	"claude-subscription-manager/internal/paths"
	"claude-subscription-manager/internal/runs"
)

// TestMain lets a test re-run this binary as csm (CSM_TEST_MAIN=1), so
// `csm delegar` can spawn its own detached runner during tests.
func TestMain(m *testing.M) {
	if os.Getenv("CSM_TEST_MAIN") == "1" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func TestParseDelegar(t *testing.T) {
	c, err := parseDelegar([]string{"faça", "--pastas", "a, b/", "--conta", "c2", "--rodadas", "1", "--model", "opus",
		"--model-validador", "haiku", "--dsp", "--sem-validar", "--sem-context-mode",
		"--permitir", "Bash(go test *)", "--permitir", "Bash(make *)"})
	if err != nil {
		t.Fatal(err)
	}
	if c.task != "faça" || !reflect.DeepEqual(c.opts.Paths, []string{"a", "b/"}) || c.opts.Account != "c2" || c.opts.Rounds != 1 ||
		c.opts.Model != "opus" || c.opts.ValidatorModel != "haiku" || !c.opts.DSP || !c.opts.NoValidate || !c.noCM ||
		!reflect.DeepEqual(c.opts.Allow, []string{"Bash(go test *)", "Bash(make *)"}) {
		t.Fatalf("%+v", c)
	}
	if c, _ := parseDelegar([]string{"x", "--permitir", "ctx_execute"}); !reflect.DeepEqual(c.opts.Allow,
		[]string{"mcp__plugin_context-mode_context-mode__ctx_execute"}) {
		t.Fatalf("ctx shorthand %+v", c.opts.Allow)
	}
	// An exact command also allows it with arguments.
	if c, _ := parseDelegar([]string{"x", "--permitir", "Bash(sh test.sh)", "--permitir", "Read"}); !reflect.DeepEqual(c.opts.Allow,
		[]string{"Bash(sh test.sh)", "Bash(sh test.sh *)", "Read"}) {
		t.Fatalf("%+v", c)
	}
	if c, _ := parseDelegar([]string{"x"}); c.opts.Rounds != 2 || c.opts.ValidatorModel != "sonnet" {
		t.Fatalf("defaults %+v", c.opts)
	}
	if c, err := parseDelegar([]string{"--aguardar", "ab12"}); err != nil || c.action != "aguardar" || c.id != "ab12" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range [][]string{nil, {"a", "b"}, {"--rodadas", "x", "t"}, {"--pastas"}, {"--lista", "t"}, {"t", "-"}, {"--xx", "t"}} {
		if _, err := parseDelegar(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func TestNodeVersionOK(t *testing.T) {
	cases := map[string]bool{"v24.15.0\n": true, "v25.1.0": true, "v24.14.9": false, "v23.11.1": false, "lixo": false}
	for in, want := range cases {
		if got := nodeVersionOK(in); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}

func TestCMLabel(t *testing.T) {
	if cmLabel("plugin", claudejson.CMPresent) != "plugin (todas as contas)" || cmLabel("mcp", claudejson.CMPresent) != "MCP" ||
		cmLabel("", claudejson.CMAbsent) != "ausente" || cmLabel("", claudejson.CMUnknown) != "desconhecido" {
		t.Fatal("labels")
	}
}

// TestDelegarSurvivesParentDeath runs `csm delegar` as a subprocess, kills it
// once the detached runner started, and checks the runner still finishes and
// leaves its report.
func TestDelegarSurvivesParentDeath(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	fake := filepath.Join(home, "fake")
	repo := filepath.Join(home, "repo")
	for _, d := range []string{bin, fake, repo, filepath.Join(home, ".claude")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, s string, perm os.FileMode) {
		if err := os.WriteFile(path, []byte(s), perm); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "claude"), fakeclaude.Script, 0o755)
	// A slow worker that leaves a process behind, like Claude's own daemon:
	// it must not keep the run "live" once the runner is gone.
	write(filepath.Join(fake, "1.sh"), "sleep 1; echo oi > b.txt; (sleep 5 >/dev/null 2>&1 &)", 0o600)
	write(filepath.Join(fake, "1.json"), fakeclaude.Reply(`{"feito":true,"resumo":"ok","duvidas":[]}`), 0o600)
	usage := `{"cachedUsageUtilization":{"fetchedAtMs":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `,"utilization":{"five_hour":{"utilization":1,"resets_at":"2099-01-01T00:00:00Z"},"seven_day":{"utilization":1,"resets_at":"2099-01-01T00:00:00Z"}}}}`
	write(filepath.Join(home, ".claude.json"), usage, 0o600)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "delegar", "--sem-context-mode", "--sem-validar", "crie b.txt")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "CSM_TEST_MAIN=1", "HOME="+home, "CSM_FAKE_DIR="+fake,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "CSM_PROFILE=", "CSM_SESSION=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(stderr)
	started := false
	for sc.Scan() {
		if strings.Contains(sc.Text(), "iniciada") {
			started = true
			break
		}
	}
	if !started {
		t.Fatal("never started")
	}
	_ = cmd.Process.Kill() // the "Claude closed" moment
	_ = cmd.Wait()

	st := runs.Store{Dir: paths.Paths{Home: home}.RunsDir()}
	deadline := time.Now().Add(15 * time.Second)
	sawLive := false
	for {
		l := st.List()
		if len(l) == 1 && l[0].State == runs.Running && st.Live(l[0].ID) {
			sawLive = true
		}
		if len(l) == 1 && l[0].State == runs.Done {
			if !sawLive {
				t.Fatal("the run never held its lock while running")
			}
			for end := time.Now().Add(2 * time.Second); st.Live(l[0].ID); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the lock outlived the runner (a child kept it)")
				}
			}
			text, code := st.Result(l[0])
			if code != 0 || !strings.Contains(text, "FEITO") {
				t.Fatalf("%d %q", code, text)
			}
			if _, err := os.Stat(filepath.Join(repo, "b.txt")); err != nil {
				t.Fatal("worker change missing")
			}
			if _, err := os.Stat(st.TaskPath(l[0].ID)); err == nil {
				t.Fatal("task text left on disk")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("runner never finished: %+v", st.List())
		}
		time.Sleep(50 * time.Millisecond)
	}
}
