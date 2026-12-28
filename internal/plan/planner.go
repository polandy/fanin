package plan

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// DefaultTimeout bounds one plan run.
const DefaultTimeout = 600 * time.Second

// Soft task-size cap: a planner splits a task above these, but no gate enforces it (SCENARIOS PL-5).
const (
	SoftMaxChangedLines = 400
	SoftMaxChangedFiles = 15
)

// Tools are the plan run's tools: it reads the repo and changes nothing (SCENARIOS PL-3).
var Tools = []string{"Read", "Glob", "Grep"}

// Request is one plan run of a plan task.
type Request struct {
	Project string
	// Dir is the project's repo directory, where the planner runs.
	Dir   string
	Base  string
	Model string
	// Text is the owner's task: a goal to explore, or a concrete plan to review.
	Text string
	// Previous and Feedback, for a revision, are the plan the owner did not approve and the owner's answer to it.
	Previous string
	Feedback string
	// Endpoint, when set, is the server the run talks to (SCENARIOS MC-18).
	Endpoint *runtime.Endpoint
}

// Result is one valid plan and what its run cost.
type Result struct {
	Plan  Plan
	Usage headless.Usage
	// Repairs are the scope paths Refine replaced; the scheduler records each as an event.
	Repairs []Repair
}

// Planner runs the plan run through a headless runtime.
type Planner struct {
	rt      *headless.Runtime
	timeout time.Duration
	repo    Repo
}

// New returns a Planner; a zero timeout means DefaultTimeout.
func New(rt *headless.Runtime, timeout time.Duration) *Planner {
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	return &Planner{rt: rt, timeout: timeout}
}

// WithRepo makes the planner check each task's scope paths against the base branch (SCENARIOS PL-8).
func (p *Planner) WithRepo(r Repo) *Planner {
	p.repo = r
	return p
}

// Plan runs the planner and parses its answer; a failed run, a timeout or junk is ErrBadPlan, never a plan. With a
// Repo, a plan naming a path that exists nowhere goes back to the planner once with the list; a second miss is
// ErrBadPlan (SCENARIOS PL-8).
func (p *Planner) Plan(ctx context.Context, req Request) (Result, error) {
	if req.Dir == "" || req.Base == "" || req.Model == "" || strings.TrimSpace(req.Text) == "" {
		return Result{}, fmt.Errorf("%w: plan request for %q needs the repo dir, the base branch, a model and the task",
			runtime.ErrInvalidSpec, req.Project)
	}
	prompt := Prompt(req)
	var usage headless.Usage
	for attempt := 0; ; attempt++ {
		out, err := p.rt.Run(ctx, headless.Spec{Model: req.Model, Prompt: prompt, Dir: req.Dir,
			AllowedTools: Tools, Timeout: p.timeout, Endpoint: req.Endpoint})
		if err != nil {
			return Result{Usage: usage}, fmt.Errorf("%w: plan run for %q failed: %w", ErrBadPlan, req.Project, err)
		}
		usage = addUsage(usage, out.Usage)
		pl, err := Parse(out.Output)
		if err != nil {
			return Result{Usage: usage}, fmt.Errorf("plan run for %q: %w; output tail: %s", req.Project, err,
				runtime.Tail([]byte(out.Output)))
		}
		if p.repo == nil {
			return Result{Plan: pl, Usage: usage}, nil
		}
		ref, err := Refine(ctx, p.repo, req.Dir, req.Base, pl)
		if err != nil {
			return Result{Usage: usage}, fmt.Errorf("%w: check the scope paths of the plan for %q: %w", ErrBadPlan,
				req.Project, err)
		}
		if len(ref.Missing) == 0 {
			return Result{Plan: ref.Plan, Usage: usage, Repairs: ref.Repairs}, nil
		}
		if attempt > 0 {
			return Result{Usage: usage}, fmt.Errorf("%w: plan run for %q again names paths that do not exist on %s: %s",
				ErrBadPlan, req.Project, req.Base, missingText(ref.Missing))
		}
		raw, err := pl.Encode()
		if err != nil {
			return Result{Usage: usage}, err
		}
		prompt = Prompt(req) + fmt.Sprintf("\nYour previous plan names paths that do not exist on %s:\n%s\n"+
			"Fix each: name an existing file, or list the path under that task's creates. Previous plan:\n```json\n%s\n```\n"+
			"Answer with the full corrected plan, one ```json block, nothing after it.\n", req.Base,
			missingText(ref.Missing), raw)
	}
}

func missingText(m []Missing) string {
	parts := make([]string, len(m))
	for i, x := range m {
		parts[i] = fmt.Sprintf("task %q: %s (does not exist)", x.Task, x.Path)
	}
	return strings.Join(parts, "\n")
}

func addUsage(a, b headless.Usage) headless.Usage {
	return headless.Usage{Input: a.Input + b.Input, Output: a.Output + b.Output, CacheRead: a.CacheRead + b.CacheRead,
		CacheCreation: a.CacheCreation + b.CacheCreation, Missing: a.Missing || b.Missing}
}

// routineRule keeps a planner from leaving routine choices to the owner.
var routineRule = "Never leave an open question to the owner about a routine choice (design, UI, wording, scope detail, " +
	"implementation): take your own recommendation and name the choice and why in the summary or the risks. Leave " +
	"to the owner only a question where " + faninmcp.NonRoutineText() + "."

// Prompt builds the planner's instructions: explore read-only, then answer with one json block of the schema.
func Prompt(req Request) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You plan a task for project %s (base branch %s). You are read-only: change nothing.\n",
		req.Project, req.Base)
	b.WriteString("Explore the repo as far as the plan needs, then answer.\n\n")
	fmt.Fprintf(&b, "If the owner's text below is a goal, use mode %q: propose %d to %d approaches, each with its "+
		"risks and non-goals, recommend one and list the tasks of that one only.\n", ModeOptions, MinApproaches,
		MaxApproaches)
	fmt.Fprintf(&b, "If it is a concrete plan, use mode %q: give no approaches, only its risks and gaps, and its "+
		"tasks.\n", ModeReview)
	b.WriteString("Each task is one pull request: a key (lowercase, digits, dashes), a title, the worker's prompt, " +
		"allowed_paths (repo-relative paths or globs it may touch; every literal path must exist on the base branch " +
		"or be listed in creates, and the spec and scenario files of the code it changes belong in it), checks (commands or acceptance points the worker " +
		"must pass) and after (keys of earlier tasks it waits for).\n")
	fmt.Fprintf(&b, "An after entry may also be the ID of an open task of project %s (not done, canceled or failed) "+
		"that the task must wait for; give no ID of another project or of a finished task.\n\n", req.Project)
	fmt.Fprintf(&b, "Keep each task small, a soft cap and no gate: at most about %d changed lines and at most about %d "+
		"files. Split a larger task into tasks chained with after, so a review chain delivers one finding cluster per "+
		"PR; keep a task above the cap only where a split would break it.\n", SoftMaxChangedLines, SoftMaxChangedFiles)
	b.WriteString(routineRule + "\n\n")
	fmt.Fprintf(&b, "Owner's task:\n%s\n", strings.TrimSpace(req.Text))
	if req.Feedback != "" {
		fmt.Fprintf(&b, "\nThe owner did not approve this plan:\n```json\n%s\n```\nOwner's feedback:\n%s\n",
			req.Previous, strings.TrimSpace(req.Feedback))
	}
	b.WriteString("\nEnd your answer with exactly one ```json block, nothing after it, of this JSON Schema:\n```json\n")
	b.Write(schemaJSON)
	b.WriteString("```\n")
	return b.String()
}

// Question is the owner question text of revision rev of a plan: it stands on its own.
func Question(project, task string, rev int, p Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Plan revision %d of task %s (project %s), mode %s: %s\n", rev, task, project, p.Mode, p.Summary)
	for i, a := range p.Approaches {
		mark := ""
		if i == p.Recommended {
			mark = " (recommended, its tasks below)"
		}
		fmt.Fprintf(&b, "\nApproach %d: %s%s\n%s\n", i+1, a.Name, mark, a.Summary)
		list(&b, "Risks", a.Risks)
		list(&b, "Non-goals", a.NonGoals)
	}
	list(&b, "Risks", p.Risks)
	list(&b, "Gaps", p.Gaps)
	b.WriteString("\nTasks:\n")
	for _, t := range p.Tasks {
		fmt.Fprintf(&b, "- %s: %s", t.Key, t.Title)
		if len(t.After) > 0 {
			fmt.Fprintf(&b, " (after %s)", strings.Join(t.After, ", "))
		}
		fmt.Fprintf(&b, "\n  paths: %s\n  checks: %s\n", orNone(t.AllowedPaths), strings.Join(t.Checks, "; "))
		if ext := p.External(t); len(ext) > 0 {
			fmt.Fprintf(&b, "  waits on existing tasks: %s\n", strings.Join(ext, ", "))
		}
	}
	b.WriteString("\nApprove to queue these tasks, drop to end the plan, or answer with text to get a revised plan.")
	return b.String()
}

func list(b *strings.Builder, head string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "%s:\n", head)
	for _, it := range items {
		fmt.Fprintf(b, "- %s\n", it)
	}
}

func orNone(paths []string) string {
	if len(paths) == 0 {
		return "any"
	}
	return strings.Join(paths, ", ")
}
