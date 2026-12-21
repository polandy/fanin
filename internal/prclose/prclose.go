// Package prclose closes the open PR of a task that ended without a merge, and sweeps the PRs that ended before
// it did (SCENARIOS PC-1 to PC-5).
package prclose

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// Forge lists the open PRs of a project and closes one with a comment; cmd/fanind's forges is the real one.
type Forge interface {
	ListOpen(ctx context.Context, p config.Project) ([]forge.PR, error)
	ClosePR(ctx context.Context, p config.Project, number int, comment string) error
}

// Tasks reads the tasks of a project and what they ran on; *store.Store is the real one.
type Tasks interface {
	ProjectTasks(ctx context.Context, project string) ([]model.Task, error)
	RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error)
	LatestEventsOf(ctx context.Context, typ model.EventType, ids []model.TaskID) (map[model.TaskID]model.Event, error)
}

var _ Tasks = (*store.Store)(nil)

// CommentHead starts the comment of every PR fanind closes.
const CommentHead = "Closed by fanin: "

// Finding is one open PR whose task ended without a merge.
type Finding struct {
	PR     int
	Branch string
	Task   model.TaskID
	// Replacement is the task at the end of the superseded_by chain; empty when none.
	Replacement model.TaskID
	Comment     string
	// Closed is set when the PR was closed; a report-only sweep leaves it false.
	Closed bool
}

// Closer finds and closes the open PRs of ended tasks.
type Closer struct {
	tasks Tasks
	f     Forge
	log   *slog.Logger
}

// New returns a Closer over tasks and f; log may be nil.
func New(tasks Tasks, f Forge, log *slog.Logger) *Closer {
	if log == nil {
		log = slog.Default()
	}
	return &Closer{tasks: tasks, f: f, log: log}
}

// Sweep lists the open PRs of p (only when a task of p ended) whose head branch or number belongs to a task that ended without a merge and that
// no live task, such as an adopting replacement, still owns. With closeThem it closes each with a comment naming the
// reason and the replacement and keeps the branch; a PR that fails to close is in the joined error and the rest go on.
func (c *Closer) Sweep(ctx context.Context, p config.Project, closeThem bool) ([]Finding, error) {
	snap, err := c.load(ctx, p.Name)
	if err != nil {
		return nil, err
	}
	if !snap.anyEnded() {
		return nil, nil
	}
	open, err := c.f.ListOpen(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("prclose: list the open PRs of project %s: %w", p.Name, err)
	}
	var out []Finding
	var errs []error
	for _, pr := range open {
		f, ok := snap.judge(pr)
		if !ok {
			continue
		}
		if closeThem {
			if err := c.f.ClosePR(ctx, p, pr.Number, f.Comment); err != nil {
				errs = append(errs, fmt.Errorf("prclose: close #%d of project %s: %w", pr.Number, p.Name, err))
			} else {
				f.Closed = true
				c.log.InfoContext(ctx, "prclose: closed the PR of an ended task", "project", p.Name, "task_id", f.Task,
					"pr", pr.Number)
			}
		}
		out = append(out, f)
	}
	return out, errors.Join(errs...)
}

// snapshot is what the store knows about the tasks of one project.
type snapshot struct {
	tasks  []model.Task
	byID   map[model.TaskID]model.Task
	runs   map[model.TaskID][]model.Run
	events map[model.TaskID]model.Event
}

// load reads the tasks of project with their runs and cancel reasons.
func (c *Closer) load(ctx context.Context, project string) (snapshot, error) {
	tasks, err := c.tasks.ProjectTasks(ctx, project)
	if err != nil {
		return snapshot{}, fmt.Errorf("prclose: read the tasks of project %s: %w", project, err)
	}
	snap := snapshot{tasks: tasks, byID: make(map[model.TaskID]model.Task, len(tasks))}
	ids := make([]model.TaskID, 0, len(tasks))
	for _, t := range tasks {
		snap.byID[t.ID] = t
		ids = append(ids, t.ID)
	}
	if snap.runs, err = c.tasks.RunsOf(ctx, ids); err != nil {
		return snapshot{}, fmt.Errorf("prclose: read the runs of project %s: %w", project, err)
	}
	if snap.events, err = c.tasks.LatestEventsOf(ctx, model.EventTaskCancelled, ids); err != nil {
		return snapshot{}, fmt.Errorf("prclose: read the cancel reasons of project %s: %w", project, err)
	}
	return snap, nil
}

// anyEnded reports whether a task ended without a merge; without one the sweep reads nothing from the forge.
func (s snapshot) anyEnded() bool { return slices.ContainsFunc(s.tasks, endedWithoutMerge) }

// owns reports whether pr is the PR of t: by number, by the task's branch or by the branch of one of its runs.
func (s snapshot) owns(t model.Task, pr forge.PR) bool {
	if t.PR == pr.Number || (t.Branch != "" && t.Branch == pr.HeadBranch) {
		return true
	}
	return slices.ContainsFunc(s.runs[t.ID], func(r model.Run) bool { return r.Branch != "" && r.Branch == pr.HeadBranch })
}

// judge says whether pr is the open PR of an ended task nobody else keeps alive, and builds its finding.
func (s snapshot) judge(pr forge.PR) (Finding, bool) {
	var ended []model.Task
	for _, t := range s.tasks {
		if !s.owns(t, pr) {
			continue
		}
		if !endedWithoutMerge(t) {
			return Finding{}, false
		}
		ended = append(ended, t)
	}
	if len(ended) == 0 {
		return Finding{}, false
	}
	t := ended[len(ended)-1]
	repl := chainEnd(s.byID, t)
	return Finding{PR: pr.Number, Branch: pr.HeadBranch, Task: t.ID, Replacement: repl.ID,
		Comment: comment(t, repl.ID, s.events[t.ID].Detail, pr.HeadBranch)}, true
}

// endedWithoutMerge reports whether t is over and its PR was not merged: canceled, superseded, or done with the PR
// still open (the caller only asks about PRs the forge lists as open). A failed task without replacement may be
// retried, so it keeps its PR.
func endedWithoutMerge(t model.Task) bool {
	switch t.State {
	case model.TaskCanceled, model.TaskDone:
		return true
	}
	return t.Superseded()
}

// chainEnd follows superseded_by from t to the first task that is not itself superseded; a broken chain gives the
// last task found, and a task without replacement gives the zero task.
func chainEnd(byID map[model.TaskID]model.Task, t model.Task) model.Task {
	var last model.Task
	seen := map[model.TaskID]bool{t.ID: true}
	for next := t.SupersededBy; next != ""; {
		n, ok := byID[next]
		if !ok || seen[n.ID] {
			break
		}
		seen[n.ID] = true
		last = n
		if !n.Superseded() {
			break
		}
		next = n.SupersededBy
	}
	return last
}

// comment is the text fanind leaves on a closed PR: the task, how it ended, its reason, the replacement, the branch.
func comment(t model.Task, repl model.TaskID, detail, branch string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%stask %s ended as %s without a merge", CommentHead, t.ID, t.State)
	if reason, _, _ := strings.Cut(detail, owner.ReplacedDetail); strings.TrimSpace(reason) != "" {
		fmt.Fprintf(&b, " (%s)", strings.TrimSpace(reason))
	}
	b.WriteString(".")
	if repl != "" {
		fmt.Fprintf(&b, " Replaced by task %s.", repl)
	}
	if branch != "" {
		fmt.Fprintf(&b, " The branch %s is kept.", branch)
	}
	return b.String()
}

// Interval is the pause between two sweeps of the periodic maintenance.
const Interval = 10 * time.Minute

// Projects names the projects the sweep covers now; a reload changes the answer.
type Projects func() []config.Project

// Run sweeps every project at once and then every Interval until ctx ends; a failed sweep is logged and tried again
// at the next tick.
func (c *Closer) Run(ctx context.Context, clk clock.Clock, projects Projects) {
	for {
		for _, p := range projects() {
			if _, err := c.Sweep(ctx, p, true); err != nil && ctx.Err() == nil {
				c.log.ErrorContext(ctx, "prclose: sweep failed", "project", p.Name, "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-clk.After(Interval):
		}
	}
}

// AfterEnd sweeps project p once, for the owner service to call after a cancel; errors are logged.
func (c *Closer) AfterEnd(ctx context.Context, p config.Project) {
	if _, err := c.Sweep(ctx, p, true); err != nil && ctx.Err() == nil {
		c.log.ErrorContext(ctx, "prclose: close after end failed", "project", p.Name, "err", err)
	}
}
