package delegate

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// git runs git in dir with extra env vars.
func git(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func IsRepo(dir string) bool {
	out, err := git(dir, nil, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

// Tree writes the whole working tree (tracked, changed and untracked files,
// minus .gitignore) as a git tree through a temporary index, so the user's
// index, branch and stash are never touched. It returns the tree hash.
func Tree(dir string) (string, error) {
	f, err := os.CreateTemp("", "csm-index-*")
	if err != nil {
		return "", err
	}
	index := f.Name()
	f.Close()
	os.Remove(index) // git creates it
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	_, _ = git(dir, env, "read-tree", "HEAD") // speeds up add -A; fails before the first commit
	if _, err := git(dir, env, "add", "-A"); err != nil {
		return "", err
	}
	out, err := git(dir, env, "write-tree")
	return strings.TrimSpace(out), err
}

// Diff, DiffStat and Changed compare two trees, with paths relative to dir.
func Diff(dir, a, b string, paths []string) (string, error) {
	return git(dir, nil, append([]string{"diff", "--relative", a, b, "--"}, paths...)...)
}

func DiffStat(dir, a, b string, paths []string) (string, error) {
	out, err := git(dir, nil, append([]string{"diff", "--stat", "--relative", a, b, "--"}, paths...)...)
	return strings.TrimRight(out, "\n"), err
}

func Changed(dir, a, b string) ([]string, error) {
	out, err := git(dir, nil, "diff", "--name-only", "--relative", a, b)
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}
