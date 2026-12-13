package intake

import (
	"context"
	"slices"
	"strings"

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
		if p.ID == r.ID || slices.Contains(r.After, p.ID) || strings.TrimSpace(r.Replaces) == string(p.ID) {
			continue
		}
		return invalidf("the text needs task %s (%s), which is still open; queue it with --after %s", p.ID, p.Title, p.ID)
	}
	return nil
}
