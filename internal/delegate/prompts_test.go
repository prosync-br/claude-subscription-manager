package delegate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSchemasAreValidJSON(t *testing.T) {
	for _, s := range []string{workerSchema, validatorSchema} {
		if !json.Valid([]byte(s)) {
			t.Fatalf("invalid schema %s", s)
		}
	}
}

func TestGitRulesCoverBareAndArgs(t *testing.T) {
	for _, want := range []string{"Bash(git stash)", "Bash(git stash *)", "Bash(git commit *)", "Bash(git add)"} {
		if !slices.Contains(gitRules, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestWorkerPromptScope(t *testing.T) {
	if p := workerPrompt("faça X", []string{"src", "lib"}); !strings.Contains(p, "Mexa só em: src, lib.") || !strings.HasSuffix(p, "TAREFA:\nfaça X") {
		t.Fatalf("%q", p)
	}
	if p := workerPrompt("faça X", nil); !strings.Contains(p, "Mexa só no que a tarefa precisa.") {
		t.Fatalf("%q", p)
	}
}

func TestWorkerPromptKeepsFilesInFolder(t *testing.T) {
	if p := workerPrompt("x", nil); !strings.Contains(p, "nem em /tmp") {
		t.Fatalf("%q", p)
	}
}

func TestValidatorPromptSaysTestsGoThroughBash(t *testing.T) {
	if p := validatorPrompt("t", "s", "", [2]string{}, true); !strings.Contains(p, "pelo Bash") {
		t.Fatalf("%q", p)
	}
}

func TestDiffBlock(t *testing.T) {
	trees := [2]string{"aaa", "bbb"}
	if got := diffBlock("", trees, false); !strings.Contains(got, "Sem diff") {
		t.Fatal(got)
	}
	if got := diffBlock("", trees, true); !strings.Contains(got, "vazio") {
		t.Fatal(got)
	}
	long := strings.Repeat("x", maxDiff+10)
	if got := diffBlock(long, trees, true); !strings.Contains(got, "git diff aaa bbb") || len(got) > maxDiff+200 {
		t.Fatalf("len %d", len(got))
	}
}

func TestRevalidatePromptOnlyReopened(t *testing.T) {
	p := revalidatePrompt([]Problem{{Blocking: true, Where: "b.txt", What: "deveria ser oi"}}, "", [2]string{}, true)
	if !strings.Contains(p, "- b.txt: deveria ser oi") || strings.Contains(p, "TAREFA") {
		t.Fatalf("%q", p)
	}
}
