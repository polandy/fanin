package intake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ThinWords is the word count below which an edited task text draws a thin-text warning (SCENARIOS IN-10).
const ThinWords = 8

// The edit errors; the API maps them to status codes.
var (
	// ErrNotEditable is an edit of a task that is not queued or has started; nothing was changed (IN-8).
	ErrNotEditable = errors.New("intake: task is not editable")
	// ErrNotYours is an edit by the queue token of a task it did not queue; nothing was changed (IN-11).
	ErrNotYours = errors.New("intake: task was not queued by the queue token")
)

// EditRequest names the fields an edit changes; a nil field keeps its value (SCENARIOS IN-7).
type EditRequest struct {
	Task     *string
	Title    *string
	Model    *string
	Priority *model.Priority
	After    *[]model.TaskID
	// AfterVerified marks the entries of After at the verified level; it applies only with After.
	AfterVerified []model.TaskID
}

// Edited is the outcome of an edit: the task as written, the fields it changed and the intake warnings on its text.
type Edited struct {
	Task     model.Task
	Fields   []string
	Warnings []string
}

// Edit changes the text, title, model, priority or waits of a queued task that never started, in one transaction
// that checks it still never started, so a racing spawn either runs the new text or the edit is ErrNotEditable
// (SCENARIOS IN-7, IN-8, IN-9). The checks of Enqueue run on the new values; nothing changes on an error.
func (s *Service) Edit(ctx context.Context, id model.TaskID, r EditRequest) (Edited, error) {
	var out Edited
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, id)
		if err != nil {
			return err
		}
		if err := checkEditor(ctx, tx, task); err != nil {
			return err
		}
		if err := checkEditable(ctx, tx, task); err != nil {
			return err
		}
		next, err := s.edited(ctx, tx, task, r)
		if err != nil {
			return err
		}
		out.Fields, err = tx.EditTask(ctx, id, task.Revision, next)
		out.Warnings = thinWarnings(next.Prompt)
		return err
	})
	if err != nil {
		return Edited{}, fmt.Errorf("intake: edit task %q: %w", id, err)
	}
	out.Task, err = s.st.Task(ctx, id)
	if err != nil {
		return Edited{}, fmt.Errorf("intake: read task %q after its edit: %w", id, err)
	}
	return out, nil
}

// checkEditor lets the queue token edit only the tasks it queued itself (SCENARIOS IN-11).
func checkEditor(ctx context.Context, tx *store.Tx, task model.Task) error {
	if model.ActorFrom(ctx) != model.ActorQueue {
		return nil
	}
	by, err := tx.QueuedBy(ctx, task.ID)
	if err != nil {
		return err
	}
	if by != model.ActorQueue {
		return fmt.Errorf("%w: task %q was queued by %q; edit it with the owner token", ErrNotYours, task.ID, by)
	}
	return nil
}

// checkEditable refuses a task that is not queued or backlog, or that ever started (SCENARIOS IN-8).
func checkEditable(ctx context.Context, tx *store.Tx, task model.Task) error {
	if !model.EditableState(task.State) {
		return fmt.Errorf("%w: task %q is %s; only a queued task that never started is edited, queue a replacement "+
			"and cancel this one with --replacement", ErrNotEditable, task.ID, task.State)
	}
	started, err := tx.Started(ctx, task.ID)
	if err != nil {
		return err
	}
	if started {
		return fmt.Errorf("%w: task %q has started its first run; queue a replacement and cancel this one with "+
			"--replacement", ErrNotEditable, task.ID)
	}
	return nil
}

// edited returns task's editable fields with r applied, checked as Enqueue checks them.
func (s *Service) edited(ctx context.Context, tx *store.Tx, task model.Task, r EditRequest) (model.TaskText, error) {
	cur := task.Text()
	next := cur
	if r.Task != nil {
		if strings.TrimSpace(*r.Task) == "" {
			return next, invalidf("empty task text; give the new text or leave it out")
		}
		next.Prompt = *r.Task
		if cur.Title == title(cur.Prompt) {
			next.Title = title(next.Prompt)
		}
	}
	if r.Title != nil {
		if strings.TrimSpace(*r.Title) == "" {
			return next, invalidf("empty title; give the new title or leave it out")
		}
		next.Title = strings.TrimSpace(*r.Title)
	}
	if r.Model != nil {
		next.Model = *r.Model
	}
	if r.Priority != nil {
		next.Priority = *r.Priority
	}
	if r.After != nil {
		next.After = unique(*r.After)
		next.AfterVerified = slices.DeleteFunc(unique(r.AfterVerified), func(id model.TaskID) bool {
			return !slices.Contains(next.After, id)
		})
	}
	req := TaskRequest{ID: task.ID, Project: task.Project, Model: next.Model, Worker: task.WorkerKind,
		After: next.After, AfterVerified: next.AfterVerified, AllowedPaths: task.AllowedPaths, Branch: task.Branch, PR: task.PR, Priority: next.Priority}
	switch task.Shape {
	case model.ShapeAnalysis:
		req.Analyze = next.Prompt
	case model.ShapePlan:
		req.Plan = next.Prompt
	default:
		req.Task = next.Prompt
	}
	if _, err := req.Validate(s.cfg.Current()); err != nil {
		return next, err
	}
	if err := checkAfter(ctx, tx, task, next.After); err != nil {
		return next, err
	}
	if next.Prompt != cur.Prompt || !slices.Equal(next.After, cur.After) {
		if err := refuseNamedPredecessor(ctx, tx, req, next.Prompt); err != nil {
			return next, err
		}
	}
	return next, nil
}

// checkAfter refuses a wait on an unknown task, a task of another project, the task itself or one that waits on it
// (SCENARIOS IN-10).
func checkAfter(ctx context.Context, tx *store.Tx, task model.Task, after []model.TaskID) error {
	for _, dep := range after {
		if dep == task.ID {
			return invalidf("after %q is the task itself; name the tasks it waits on", dep)
		}
		d, err := tx.TaskRef(ctx, dep)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return invalidf("after %q is no task; list the tasks with 'fanin task list'", dep)
		case err != nil:
			return err
		case d.Project != task.Project:
			return invalidf("after %q belongs to project %s, not %s", dep, d.Project, task.Project)
		}
	}
	all, err := tx.ProjectTasks(ctx, task.Project)
	if err != nil {
		return err
	}
	if path := waitCycle(all, task.ID, after); path != nil {
		ids := make([]string, 0, len(path))
		for _, id := range path {
			ids = append(ids, string(id))
		}
		return invalidf("after would make task %s wait on itself: %s; drop one of these waits", task.ID,
			strings.Join(ids, " -> "))
	}
	return nil
}

// waitCycle returns the waits from id back to id once id waits on after, or nil.
func waitCycle(all []model.Task, id model.TaskID, after []model.TaskID) []model.TaskID {
	waits := make(map[model.TaskID][]model.TaskID, len(all))
	for _, t := range all {
		waits[t.ID] = t.After
	}
	waits[id] = after
	seen := map[model.TaskID]bool{}
	var walk func(n model.TaskID, path []model.TaskID) []model.TaskID
	walk = func(n model.TaskID, path []model.TaskID) []model.TaskID {
		path = append(slices.Clone(path), n)
		if n == id && len(path) > 1 {
			return path
		}
		if seen[n] {
			return nil
		}
		seen[n] = true
		for _, a := range waits[n] {
			if p := walk(a, path); p != nil {
				return p
			}
		}
		return nil
	}
	return walk(id, nil)
}

// thinWarnings warns about a text of fewer than ThinWords words: a worker that gets it asks or guesses (IN-10).
func thinWarnings(text string) []string {
	if n := len(strings.Fields(text)); n < ThinWords {
		return []string{fmt.Sprintf("the text has %d words; a worker needs the goal, the behaviour and the tests, "+
			"aim for %d words or more", n, ThinWords)}
	}
	return nil
}

// unique returns ids without repeats, in their first order.
func unique(ids []model.TaskID) []model.TaskID {
	out := make([]model.TaskID, 0, len(ids))
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
