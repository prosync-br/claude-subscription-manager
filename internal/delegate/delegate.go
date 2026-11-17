package delegate

import (
	"io"

	"claude-subscription-manager/internal/runner"
)

// Options is what the user asked for (saved as opcoes.json by the CLI).
type Options struct {
	Paths          []string `json:"paths,omitempty"`
	Account        string   `json:"account,omitempty"`
	Rounds         int      `json:"rounds"`
	Model          string   `json:"model,omitempty"`
	ValidatorModel string   `json:"validatorModel,omitempty"`
	DSP            bool     `json:"dsp,omitempty"`
	NoValidate     bool     `json:"noValidate,omitempty"`
	ContextMode    bool     `json:"contextMode"`
	Skip           []string `json:"skip,omitempty"` // accounts without context-mode
}

// Deps is what Run needs from the outside.
type Deps struct {
	R      runner.Runner   // Cwd is the project folder
	Bin    string          // claude binary
	Log    io.Writer       // progress lines (the run's log)
	Stats  string          // stats.jsonl ("" turns stats off)
	TaskID string          // run id, groups stats per delegation
	Others func() []string // paths other live delegations claim (nil → none)
}
