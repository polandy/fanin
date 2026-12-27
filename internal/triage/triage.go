// Package triage asks a short read-only headless run why a run's fix rounds failed, before fanind rolls the run
// over or asks the owner (spec: docs/dev/spec/sched.md#failure-triage; SCENARIOS TR-1, TR-5).
package triage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
)

// Class is the kind of failure a triage names.
type Class = model.TriageClass

// The classes a triage run may answer, and ClassFailed for a triage that gave none.
const (
	ClassBrief       = model.TriageBrief
	ClassEnvironment = model.TriageEnvironment
	ClassFlaky       = model.TriageFlaky
	ClassCapability  = model.TriageCapability
	ClassFailed      = model.TriageFailed
)

// Classes are the classes a triage run may answer.
var Classes = []Class{ClassBrief, ClassEnvironment, ClassFlaky, ClassCapability}

// The limits of one triage run: short and cheap.
const (
	DefaultTimeout = 5 * time.Minute
	MaxTurns       = 8
)

// Tools are the triage run's tools: it reads the repo and changes nothing.
var Tools = []string{"Read", "Glob", "Grep"}

// ErrBadTriage is a triage run that failed or whose last line is no valid TRIAGE line; it is never a class.
var ErrBadTriage = errors.New("triage: no valid triage")

var lastLine = regexp.MustCompile(`^TRIAGE (` + string(ClassBrief) + `|` + string(ClassEnvironment) + `|` +
	string(ClassFlaky) + `|` + string(ClassCapability) + `): (\S.*)$`)

// Request is one triage of one failed run.
type Request struct {
	Project string
	// Dir is the project's repo directory, where the triage runs.
	Dir string
	// Model overrides the triager's model for this project; empty keeps it.
	Model string
	// Task is the task text the run worked on.
	Task string
	// Red is the gate's red; Evidence the failing step and its first error, when fanind read them.
	Red      string
	Evidence string
	// Decisions are the worker's recorded decisions of the task, one line each; they are never owner-only (SCENARIOS TR-10).
	Decisions []string
	// Endpoint, when set, is the server the run talks to (SCENARIOS MC-16).
	Endpoint *runtime.Endpoint
}

// Result is a class with its one-line diagnosis and what the run cost.
type Result struct {
	Class     Class
	Diagnosis string
	Usage     headless.Usage
}

// Triager runs the triage through a headless runtime.
type Triager struct {
	rt      *headless.Runtime
	model   string
	timeout time.Duration
}

// New returns a Triager on model; a zero timeout means DefaultTimeout.
func New(rt *headless.Runtime, model string, timeout time.Duration) *Triager {
	return &Triager{rt: rt, model: model, timeout: cmp.Or(timeout, DefaultTimeout)}
}

// Triage runs the triage and reads its last line; a failed run, a timeout or junk is ErrBadTriage, never a class.
func (t *Triager) Triage(ctx context.Context, req Request) (Result, error) {
	if req.Dir == "" || strings.TrimSpace(req.Task) == "" {
		return Result{}, fmt.Errorf("%w: triage request for %q needs the repo dir and the task text",
			runtime.ErrInvalidSpec, req.Project)
	}
	out, err := t.rt.Run(ctx, headless.Spec{Model: cmp.Or(req.Model, t.model), Prompt: Prompt(req), Dir: req.Dir,
		AllowedTools: Tools, MaxTurns: MaxTurns, Timeout: t.timeout, Endpoint: req.Endpoint})
	if err != nil {
		return Result{}, fmt.Errorf("%w: triage run for %q failed: %w", ErrBadTriage, req.Project, err)
	}
	class, diag, err := Parse(out.Output)
	if err != nil {
		return Result{Usage: out.Usage}, fmt.Errorf("triage run for %q: %w; output tail: %s", req.Project, err,
			runtime.Tail([]byte(out.Output)))
	}
	return Result{Class: class, Diagnosis: diag, Usage: out.Usage}, nil
}

// Parse reads the last line of output as `TRIAGE <class>: <diagnosis>`; anything else is ErrBadTriage.
func Parse(output string) (Class, string, error) {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	m := lastLine.FindStringSubmatch(strings.TrimSpace(lines[len(lines)-1]))
	if m == nil {
		return "", "", fmt.Errorf("%w: the last line is not `TRIAGE %s: <diagnosis>`", ErrBadTriage, choices())
	}
	return Class(m[1]), strings.TrimSpace(m[2]), nil
}

func choices() string {
	names := make([]string, len(Classes))
	for i, c := range Classes {
		names[i] = string(c)
	}
	return strings.Join(names, "|")
}

// Prompt builds the triage instructions: read-only, the task and the failure, one TRIAGE line at the end.
func Prompt(req Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "A worker of project %s failed its fix rounds. You triage why. You are read-only: change "+
		"nothing, and keep it short.\n\n", req.Project)
	fmt.Fprintf(&b, "Task text:\n%s\n\nGate red:\n%s\n", strings.TrimSpace(req.Task), req.Red)
	if req.Evidence != "" {
		fmt.Fprintf(&b, "Failing step and first error:\n%s\n", req.Evidence)
	}
	if len(req.Decisions) > 0 {
		b.WriteString("\nDecisions the worker already recorded (its own choices, settled by recommendation):\n")
		for _, d := range req.Decisions {
			fmt.Fprintf(&b, "- %s\n", d)
		}
		fmt.Fprintf(&b, "A choice listed here is never owner-only: never `%s` for it; the worker fixes the red.\n", ClassBrief)
	}
	b.WriteString("\nSort the failure into one class:\n")
	fmt.Fprintf(&b, "- %s: the task text is wrong or ambiguous.\n", ClassBrief)
	fmt.Fprintf(&b, "- %s: tooling, secrets, the host or the forge are broken; nix \"copying path\" lines are normal, only a real fetch error counts.\n", ClassEnvironment)
	fmt.Fprintf(&b, "- %s: a nondeterministic test or CI (timeout, hang, crash); it stays red and gets a fix task, never a rerun.\n", ClassFlaky)
	fmt.Fprintf(&b, "- %s: the task is sound and the model could not do it.\n", ClassCapability)
	b.WriteString("End your answer with exactly one last line, nothing after it:\n")
	fmt.Fprintf(&b, "TRIAGE %s: <diagnosis>\n", choices())
	return b.String()
}
