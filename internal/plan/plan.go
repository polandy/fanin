// Package plan reads the answer of a plan run: approaches with risks and non-goals, or a review of the owner's own
// plan, then a task list (spec: docs/dev/spec/plan.md; SCENARIOS PL-2).
package plan

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/polandy/fanin/internal/scope"
)

//go:embed plan.schema.json
var schemaJSON []byte

// schemaURL is where the embedded schema is registered; it never resolves against the network.
const schemaURL = "https://fanin.invalid/schema/plan.schema.json"

// Mode says what the planner was asked for.
type Mode string

// The plan modes.
const (
	// ModeOptions proposes MinApproaches to MaxApproaches approaches and the tasks of the recommended one.
	ModeOptions Mode = "options"
	// ModeReview checks a concrete owner plan: only risks and gaps, no approaches.
	ModeReview Mode = "review"
)

// The approach count of an options plan.
const (
	MinApproaches = 2
	MaxApproaches = 3
)

// ErrBadPlan is a plan run that failed or whose answer is no valid plan; nothing is queued from it.
var ErrBadPlan = errors.New("plan: no valid plan")

// Approach is one way to do the owner's task.
type Approach struct {
	Name     string   `json:"name"`
	Summary  string   `json:"summary"`
	Risks    []string `json:"risks"`
	NonGoals []string `json:"non_goals"`
}

// Task is one task the plan queues once the owner approves it.
type Task struct {
	// Key names the task within the plan; the queued task's ID is "<plan task ID>-<key>".
	Key   string `json:"key"`
	Title string `json:"title"`
	// Prompt is the worker's task; Checks are what the worker must pass and the review verifies.
	Prompt       string   `json:"prompt"`
	Model        string   `json:"model,omitempty"`
	AllowedPaths []string `json:"allowed_paths"`
	// Creates lists the allowed_paths the task creates, so they need not exist on the base branch.
	Creates []string `json:"creates,omitempty"`
	Checks  []string `json:"checks"`
	// After names keys of earlier tasks of the plan.
	After []string `json:"after,omitempty"`
}

// Plan is one plan revision.
type Plan struct {
	Mode       Mode       `json:"mode"`
	Summary    string     `json:"summary"`
	Approaches []Approach `json:"approaches,omitempty"`
	// Recommended is the index into Approaches whose tasks Tasks lists.
	Recommended int      `json:"recommended"`
	Risks       []string `json:"risks,omitempty"`
	Gaps        []string `json:"gaps,omitempty"`
	Tasks       []Task   `json:"tasks"`
}

var (
	fenceRe = regexp.MustCompile("(?s)```json[ \t]*\r?\n(.*?)\r?\n[ \t]*```")
	schema  = sync.OnceValues(func() (*jsonschema.Schema, error) {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
		if err != nil {
			return nil, err
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource(schemaURL, doc); err != nil {
			return nil, err
		}
		return c.Compile(schemaURL)
	})
)

// Parse reads the last ```json block of output as a plan, checked against the embedded schema and the plan rules.
// Anything else is ErrBadPlan, never a plan.
func Parse(output string) (Plan, error) {
	blocks := fenceRe.FindAllStringSubmatch(output, -1)
	if len(blocks) == 0 {
		return Plan{}, fmt.Errorf("%w: the answer has no ```json block; end it with the plan as one json block", ErrBadPlan)
	}
	raw := blocks[len(blocks)-1][1]
	sch, err := schema()
	if err != nil {
		return Plan{}, fmt.Errorf("plan: embedded schema: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return Plan{}, fmt.Errorf("%w: the json block does not parse: %w", ErrBadPlan, err)
	}
	if err := sch.Validate(doc); err != nil {
		return Plan{}, fmt.Errorf("%w: the json block breaks plan.schema.json: %w", ErrBadPlan, err)
	}
	var p Plan
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Plan{}, fmt.Errorf("%w: decode the json block: %w", ErrBadPlan, err)
	}
	if err := p.Check(); err != nil {
		return Plan{}, err
	}
	return p, nil
}

// Check applies the rules the schema cannot state: the mode's approaches, unique keys, After only on earlier keys
// or on IDs of existing tasks (the caller checks those, SCENARIOS PL-7) and each task's scope (scope.Validate).
func (p Plan) Check() error {
	switch p.Mode {
	case ModeOptions:
		if n := len(p.Approaches); n < MinApproaches || n > MaxApproaches {
			return fmt.Errorf("%w: mode %s with %d approaches; give %d to %d", ErrBadPlan, p.Mode, n, MinApproaches,
				MaxApproaches)
		}
		if p.Recommended < 0 || p.Recommended >= len(p.Approaches) {
			return fmt.Errorf("%w: recommended %d; pick an approach index from 0 to %d", ErrBadPlan, p.Recommended,
				len(p.Approaches)-1)
		}
	case ModeReview:
		if len(p.Approaches) > 0 || p.Recommended != 0 {
			return fmt.Errorf("%w: mode %s with approaches; a review gives only risks and gaps", ErrBadPlan, p.Mode)
		}
	default:
		return fmt.Errorf("%w: mode %q; use %s or %s", ErrBadPlan, p.Mode, ModeOptions, ModeReview)
	}
	keys := make(map[string]bool, len(p.Tasks))
	for _, t := range p.Tasks {
		keys[t.Key] = true
	}
	seen := make(map[string]bool, len(p.Tasks))
	for _, t := range p.Tasks {
		if seen[t.Key] {
			return fmt.Errorf("%w: task key %q appears twice; make keys unique", ErrBadPlan, t.Key)
		}
		for _, a := range t.After {
			if keys[a] && !seen[a] {
				return fmt.Errorf("%w: task %q is after %q, which is no earlier task of the plan", ErrBadPlan, t.Key, a)
			}
		}
		if err := scope.Validate(t.AllowedPaths); err != nil {
			return fmt.Errorf("%w: task %q allowed_paths: %w", ErrBadPlan, t.Key, err)
		}
		for _, c := range t.Creates {
			if !slices.Contains(t.AllowedPaths, c) {
				return fmt.Errorf("%w: task %q creates %q, which is no entry of its allowed_paths; add it there", ErrBadPlan,
					t.Key, c)
			}
		}
		seen[t.Key] = true
	}
	return nil
}

// External returns the After entries of t that name no task of the plan: IDs of existing tasks.
func (p Plan) External(t Task) []string {
	var ext []string
	for _, a := range t.After {
		if !slices.ContainsFunc(p.Tasks, func(o Task) bool { return o.Key == a }) {
			ext = append(ext, a)
		}
	}
	return ext
}

// Encode returns p as the json the store keeps.
func (p Plan) Encode() (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("plan: encode: %w", err)
	}
	return string(b), nil
}

// Decode reads a plan the store kept; a plan that no longer passes Check is ErrBadPlan.
func Decode(raw string) (Plan, error) {
	var p Plan
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Plan{}, fmt.Errorf("%w: decode the stored plan: %w", ErrBadPlan, err)
	}
	return p, p.Check()
}

// TaskPrompt is the queued task's prompt: the plan task's prompt, then its checks for the worker and the review.
func (t Task) TaskPrompt() string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(t.Prompt))
	b.WriteString("\n\nChecks (make each pass; the review verifies them):\n")
	for _, c := range t.Checks {
		fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(c))
	}
	return b.String()
}
