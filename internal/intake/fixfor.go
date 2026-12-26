package intake

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// FixForKey leads the suspect-test key that ties a task added with --fix-for to the task it fixes.
const FixForKey = "fix-for:"

// joinFixLane puts a task added with FixFor into the fix lane and links it to what it fixes (SCENARIOS CH-8).
func joinFixLane(ctx context.Context, tx *store.Tx, r TaskRequest, task model.Task) error {
	if r.FixFor == "" {
		return nil
	}
	cause := model.CauseOfText("", task.Title+"\n"+task.Prompt)
	if _, _, err := tx.EnterFixLane(ctx, task.ID, task.OwnerTask, cause, r.Force); err != nil {
		return err
	}
	return linkFix(ctx, tx, r, task.ID)
}

// checkFoundBy refuses an unknown found_by naming the six values; empty is an unknown finder (SCENARIOS SF-101).
func (r TaskRequest) checkFoundBy() error {
	if r.FoundBy == "" || slices.Contains(model.AllFoundBy, r.FoundBy) {
		return nil
	}
	names := make([]string, len(model.AllFoundBy))
	for i, v := range model.AllFoundBy {
		names[i] = string(v)
	}
	return invalidf("found_by %q is unknown; use %s, or leave it empty when the finder is unknown", r.FoundBy,
		strings.Join(names, ", "))
}

// linkFix resolves r.FixFor to a task of the project, a PR a task holds or a hold, and makes the task id its fix: the
// target waits for it and resumes once it merges (SCENARIOS CH-8, BR-6).
func linkFix(ctx context.Context, tx *store.Tx, r TaskRequest, id model.TaskID) error {
	target, hold, err := resolveFix(ctx, tx, r)
	if err != nil {
		return err
	}
	if hold || target == "" {
		return nil
	}
	key := FixForKey + string(target)
	if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: r.Project, Test: key, TaskID: target, FixTask: id}); err != nil {
		return err
	}
	return tx.AddSuspectWait(ctx, r.Project, key, target)
}

// resolveFix returns the task r.FixFor names, or hold when it names an active hold of the project.
func resolveFix(ctx context.Context, tx *store.Tx, r TaskRequest) (model.TaskID, bool, error) {
	t, err := tx.Task(ctx, model.TaskID(r.FixFor))
	switch {
	case err == nil && t.Project == r.Project:
		return t.ID, false, nil
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return "", false, err
	}
	holds, err := tx.Holds(ctx, r.Project)
	if err != nil {
		return "", false, err
	}
	for _, h := range holds {
		if h.ID == r.FixFor {
			return "", true, nil
		}
	}
	if pr, err := strconv.Atoi(r.FixFor); err == nil && pr > 0 {
		tasks, err := tx.ProjectTasks(ctx, r.Project)
		if err != nil {
			return "", false, err
		}
		for _, t := range tasks {
			runs, err := tx.Runs(ctx, t.ID)
			if err != nil {
				return "", false, err
			}
			if o, ok := model.HeldPR(t, runs); ok && o.PR == pr {
				return t.ID, false, nil
			}
		}
	}
	return "", false, invalidf("fix-for %q is no task, PR or active hold of project %s; list them with 'fanin task list' "+
		"and 'fanin hold list'", r.FixFor, r.Project)
}
