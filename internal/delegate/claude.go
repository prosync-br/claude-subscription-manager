package delegate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"claude-subscription-manager/internal/runner"
	"claude-subscription-manager/internal/session"
)

// Usage is the token count of one claude -p call.
type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
}

// cliResult is the part of `claude -p --output-format json` csm reads.
// With --json-schema the answer is in structured_output, which is absent
// when the model gave none (code.claude.com/docs/en/headless).
type cliResult struct {
	IsError    bool            `json:"is_error"`
	Result     string          `json:"result"`
	CostUSD    float64         `json:"total_cost_usd"`
	Structured json.RawMessage `json:"structured_output"`
	Usage      struct {
		Input      int `json:"input_tokens"`
		Output     int `json:"output_tokens"`
		CacheRead  int `json:"cache_read_input_tokens"`
		CacheWrite int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

type callResult struct {
	Data    json.RawMessage // structured output; nil when the model gave none
	Text    string          // end of the raw output, for error reports
	CostUSD float64
	Usage   Usage
	Limited bool
	Seconds float64
}

// caller runs claude -p on an account inside the project folder.
type caller struct {
	Bin       string
	Dir       string
	MarkerDir string
	Env       func(account string) []string
}

// call runs one headless turn. The prompt goes through stdin: other users
// can't read it in ps, and it has no per-argument size limit (128 KiB on
// Linux) for big diffs. The variadic --allowedTools/--disallowedTools go last,
// so they swallow nothing.
// In -p mode nobody can answer a permission prompt, so whatever is not in
// allowed (or the user's own allow rules) is refused. The limit hook csm run
// uses tells a turn that ended on the limit.
func (c caller) call(account, prompt string, flags, allowed, disallowed []string) (callResult, error) {
	if err := os.MkdirAll(c.MarkerDir, 0o700); err != nil {
		return callResult{}, err
	}
	marker := filepath.Join(c.MarkerDir, session.NewID()+".json")
	defer os.Remove(marker)
	settings, err := runner.HookSettings(marker)
	if err != nil {
		return callResult{}, err
	}
	args := append([]string{"-p"}, flags...)
	args = append(args, "--output-format", "json", "--settings", settings)
	if len(allowed) > 0 {
		args = append(append(args, "--allowedTools"), allowed...)
	}
	if len(disallowed) > 0 {
		args = append(append(args, "--disallowedTools"), disallowed...)
	}
	cmd := exec.Command(c.Bin, args...)
	cmd.Dir, cmd.Env = c.Dir, c.Env(account)
	cmd.Stdin = strings.NewReader(prompt)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	runErr := cmd.Run()
	res := callResult{Seconds: time.Since(start).Seconds(), Text: lastLines(out.String(), 20), Limited: runner.LimitHit(marker)}
	var r cliResult
	if !decodeLast(out.Bytes(), &r) {
		switch {
		case res.Limited:
			return res, nil
		case runErr != nil:
			return res, fmt.Errorf("claude falhou (%v): %s", runErr, res.Text)
		}
		return res, fmt.Errorf("saída do claude ilegível: %s", res.Text)
	}
	res.CostUSD = r.CostUSD
	res.Usage = Usage{Input: r.Usage.Input, Output: r.Usage.Output, CacheRead: r.Usage.CacheRead, CacheWrite: r.Usage.CacheWrite}
	res.Data = structured(r)
	return res, nil
}

// decodeLast parses the last output line that is a JSON object.
func decodeLast(b []byte, v any) bool {
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), v) == nil {
			return true
		}
	}
	return false
}

// structured is the schema answer, falling back to a JSON block in the text.
func structured(r cliResult) json.RawMessage {
	if len(r.Structured) > 0 && string(r.Structured) != "null" {
		return r.Structured
	}
	s := strings.TrimSpace(r.Result)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
	if strings.HasPrefix(s, "{") && json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	return nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
