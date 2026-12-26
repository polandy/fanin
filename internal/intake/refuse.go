package intake

import (
	"context"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// refuseDuplicateFix refuses a CI fix task of a base and checks that an open task of the project already fixes, so
// a hand-queued and an auto-queued fix never both run (SCENARIOS GH-32).
func refuseDuplicateFix(ctx context.Context, tx *store.Tx, task model.Task) error {
	base, checks, ok := model.FixChecks(task.Title)
	if !ok {
		return nil
	}
	tasks, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		b, c, ok := model.FixChecks(t.Title)
		if ok && b == base && slices.Equal(c, checks) && !t.State.Terminal() {
			return invalidf("a fix of %s on %s is already queued as task %s; wait for it or cancel it first", strings.Join(checks, ", "),
				base, t.ID)
		}
	}
	return nil
}

// refuseNamedPredecessor refuses a text that says it needs an open task of the project that r.After does not name,
// so the task does not start, find its predecessor missing and ask the owner (SCENARIOS IN-6).
func refuseNamedPredecessor(ctx context.Context, tx *store.Tx, r TaskRequest, text string) error {
	tasks, err := tx.ProjectTasks(ctx, r.Project)
	if err != nil {
		return err
	}
	for _, p := range model.NamedPredecessors(text, tasks) {
		covered, started := r.covers(p.ID)
		if covered {
			continue
		}
		if started {
			return startedWaitError(p.ID, p.Title)
		}
		return invalidf("the text needs task %s (%s), which is still open; queue it with --after %s", p.ID, p.Title, p.ID)
	}
	return nil
}

// refuseNamedForeign is refuseNamedPredecessor for the other projects of cfg, by ID only (SCENARIOS XP-4).
func refuseNamedForeign(ctx context.Context, tx *store.Tx, cfg config.Config, r TaskRequest, text string) error {
	for _, project := range cfg.ProjectNames() {
		if project == r.Project {
			continue
		}
		tasks, err := tx.ProjectTasks(ctx, project)
		if err != nil {
			return err
		}
		for i := range tasks {
			tasks[i].Title = "" // another project's title is no match
		}
		for _, p := range model.NamedPredecessors(text, tasks) {
			covered, started := r.covers(p.ID)
			if covered {
				continue
			}
			if started {
				return startedWaitError(p.ID, "project "+project)
			}
			return invalidf("the text needs task %s (project %s), which is still open; queue it with --after %s",
				p.ID, project, p.ID)
		}
	}
	return nil
}

// covers reports whether r needs no wait on id: it is r itself, replaced by r, or waited for to its merge or
// verification. started is true when r waits on id only until it has started, which does not cover a text that
// needs id on main.
func (r TaskRequest) covers(id model.TaskID) (covered, started bool) {
	if id == r.ID || strings.TrimSpace(r.Replaces) == string(id) {
		return true, false
	}
	if !slices.Contains(r.After, id) {
		return false, false
	}
	if r.levelOf(id) == model.AfterStarted {
		return false, true
	}
	return true, false
}

// startedWaitError refuses a text that needs id on main when r waits for it only until it has started.
func startedWaitError(id model.TaskID, what string) error {
	return invalidf("the text needs task %s (%s), and --after %s%s%s does not wait for its merge; "+
		"use --after %s", id, what, id, model.AfterLevelSep, model.AfterStarted, id)
}
