// Package headless runs short, one-shot claude sessions (`claude -p`) for pickers and reviews.
package headless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
)

// Command is the claude binary, resolved on PATH.
const Command = "claude"

// PermissionAcceptEdits lets the run edit files and run filesystem commands in its working directories unasked.
const PermissionAcceptEdits = "acceptEdits"

// ErrTimeout is returned when the process ran past Spec.Timeout and was killed.
var ErrTimeout = errors.New("headless: run timed out")

// Spec is one headless run.
type Spec struct {
	Model  string
	Prompt string
	// Dir is the working directory of the process.
	Dir string
	// AllowedTools are claude's tool rules; empty allows none beyond claude's defaults.
	AllowedTools []string
	// DisallowedTools are claude's deny rules; they win over AllowedTools.
	DisallowedTools []string
	// AddDirs are working directories besides Dir the tools may read and write.
	AddDirs []string
	// PermissionMode is claude's --permission-mode; empty keeps claude's default. An Endpoint run is always default.
	PermissionMode string
	// MaxTurns caps the agentic turns of the run (--max-turns); 0 leaves claude's default.
	MaxTurns int
	Timeout  time.Duration
	// Env entries (KEY=value) are added to the process environment.
	Env []string
	// Endpoint, when set, is the server the run talks to, with its model in place of Model (SCENARIOS MC-18).
	Endpoint *runtime.Endpoint
}

// Usage is the token count of one run.
type Usage struct {
	Input         int
	Output        int
	CacheCreation int
	CacheRead     int
	// Missing is set when a started run gave no token count: the cost is unknown, not zero.
	Missing bool
}

// Total is every token of the run.
func (u Usage) Total() int { return u.Input + u.Output + u.CacheCreation + u.CacheRead }

// Denial is a tool call claude refused for lack of a permission rule.
type Denial struct {
	Tool string
	// Command is the Bash command; empty for other tools.
	Command string
}

// Result is the final answer of a run and what it cost.
type Result struct {
	Output string
	Usage  Usage
	// Denials are the tool calls refused during the run.
	Denials []Denial
}

// Runtime starts headless runs through a runtime.Runner, which enforces Spec.Timeout.
type Runtime struct {
	runner runtime.Runner
}

// New returns a Runtime.
func New(r runtime.Runner) *Runtime {
	return &Runtime{runner: r}
}

// claudeAnswer is the part of `--output-format json` fanin reads.
type claudeAnswer struct {
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
	Usage   *struct {
		Input         int `json:"input_tokens"`
		Output        int `json:"output_tokens"`
		CacheCreation int `json:"cache_creation_input_tokens"`
		CacheRead     int `json:"cache_read_input_tokens"`
	} `json:"usage"`
	// Models holds the tokens by model; for a skill in a forked context usage is zero and only this counts them.
	Models map[string]struct {
		Input         int `json:"inputTokens"`
		Output        int `json:"outputTokens"`
		CacheCreation int `json:"cacheCreationInputTokens"`
		CacheRead     int `json:"cacheReadInputTokens"`
	} `json:"modelUsage"`
	Denials []struct {
		Tool  string `json:"tool_name"`
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	} `json:"permission_denials"`
}

// usage is the answer's token count, Missing when neither usage nor modelUsage counts a token.
func (a claudeAnswer) usage() Usage {
	var u Usage
	if a.Usage != nil {
		u = Usage{Input: a.Usage.Input, Output: a.Usage.Output, CacheCreation: a.Usage.CacheCreation, CacheRead: a.Usage.CacheRead}
	}
	if u.Total() == 0 {
		for _, m := range a.Models {
			u.Input += m.Input
			u.Output += m.Output
			u.CacheCreation += m.CacheCreation
			u.CacheRead += m.CacheRead
		}
	}
	u.Missing = u.Total() == 0
	return u
}

func (s Spec) validate() error {
	switch {
	case s.Model == "":
		return fmt.Errorf("%w: headless model is empty; set the worker kind's picker model", runtime.ErrInvalidSpec)
	case s.Prompt == "":
		return fmt.Errorf("%w: headless prompt is empty; build the prompt before the run", runtime.ErrInvalidSpec)
	case s.Timeout <= 0:
		return fmt.Errorf("%w: headless timeout is %s; set a positive timeout", runtime.ErrInvalidSpec, s.Timeout)
	}
	return nil
}

// argv is claude's command line; rules are those of the repository, for an Endpoint run only (SCENARIOS MC-23).
func (s Spec) argv(rules runtime.RepoRules) []string {
	model, mode := s.Model, s.PermissionMode
	if s.Endpoint != nil {
		model, mode = s.Endpoint.Model, runtime.PermissionDefault
	}
	argv := []string{Command, "-p", "--output-format", "json", "--model", model}
	if s.MaxTurns > 0 {
		argv = append(argv, "--max-turns", strconv.Itoa(s.MaxTurns))
	}
	if mode != "" {
		argv = append(argv, "--permission-mode", mode)
	}
	for _, d := range s.AddDirs {
		argv = append(argv, "--add-dir", d)
	}
	if len(s.AllowedTools) > 0 {
		argv = append(argv, "--allowedTools", strings.Join(s.AllowedTools, ","))
	}
	if len(s.DisallowedTools) > 0 {
		argv = append(argv, "--disallowedTools", strings.Join(s.DisallowedTools, ","))
	}
	return s.Endpoint.Wrap(append(argv, rules.HeadlessArgs()...))
}

// Run starts claude with the prompt on stdin and waits for its answer; a run past Timeout is killed (ErrTimeout). A
// failed run still gives its Usage: Missing without a reading, zero when claude never started.
func (r *Runtime) Run(ctx context.Context, spec Spec) (Result, error) {
	if err := spec.validate(); err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, fmt.Errorf("headless %s run in %s: %w", spec.Model, spec.Dir, err)
	}
	if err := spec.Endpoint.Ready(true); err != nil {
		return Result{}, fmt.Errorf("headless %s run in %s: %w", spec.Model, spec.Dir, err)
	}
	var rules runtime.RepoRules
	if spec.Endpoint != nil {
		var err error
		if rules, err = runtime.LocalRepoRules(spec.Dir); err != nil {
			return Result{}, fmt.Errorf("headless %s run in %s: %w", spec.Model, spec.Dir, err)
		}
	}
	env := slices.Concat(spec.Env, spec.Endpoint.Env())
	res, err := r.runner.Run(ctx, runtime.Cmd{Argv: spec.argv(rules), Stdin: []byte(spec.Prompt), Dir: spec.Dir,
		Env: env, Timeout: spec.Timeout})
	if err != nil {
		return Result{Usage: failedUsage(res.Stdout, err)}, runError(spec, res, err)
	}
	out, err := parse(res.Stdout)
	if err != nil {
		if lerr := limited(res); lerr != nil {
			err = fmt.Errorf("headless %s run in %s: %w", spec.Model, spec.Dir, lerr)
		}
	}
	return out, err
}

func runError(spec Spec, res runtime.Result, err error) error {
	if errors.Is(err, runtime.ErrTimeout) {
		return fmt.Errorf("%w after %s: output tail: %s", ErrTimeout, spec.Timeout, runtime.Tail(res.Stdout))
	}
	if lerr := limited(res); lerr != nil {
		err = lerr
	}
	return fmt.Errorf("headless %s run in %s: %w", spec.Model, spec.Dir, err)
}

// failedUsage is the usage of a run that ended in err: zero when the process never started.
func failedUsage(stdout []byte, err error) Usage {
	var start *fs.PathError
	if errors.Is(err, runtime.ErrProgramMissing) || errors.Is(err, runtime.ErrDirMissing) || errors.As(err, &start) {
		return Usage{}
	}
	var a claudeAnswer
	if json.Unmarshal(stdout, &a) != nil {
		return Usage{Missing: true}
	}
	return a.usage()
}

// limited is the usage-limit error of a failed run whose output shows the notice, else nil (SCENARIOS GH-64).
func limited(res runtime.Result) error {
	for _, out := range [][]byte{res.Stdout, res.Stderr} {
		if n, ok := quota.Find(strings.ReplaceAll(string(out), `\n`, "\n")); ok {
			return &quota.LimitedError{Notice: n}
		}
	}
	return nil
}

func parse(stdout []byte) (Result, error) {
	var a claudeAnswer
	if err := json.Unmarshal(stdout, &a); err != nil {
		return Result{Usage: Usage{Missing: true}}, fmt.Errorf("%w: claude -p answered no JSON (%w): %s", runtime.ErrOddAnswer, err, runtime.Tail(stdout))
	}
	if a.IsError || a.Result == "" {
		return Result{Usage: a.usage()}, fmt.Errorf("%w: claude -p reported an error or an empty result: %s", runtime.ErrOddAnswer, runtime.Tail(stdout))
	}
	res := Result{Output: a.Result, Usage: a.usage()}
	for _, d := range a.Denials {
		res.Denials = append(res.Denials, Denial{Tool: d.Tool, Command: d.Input.Command})
	}
	return res, nil
}
