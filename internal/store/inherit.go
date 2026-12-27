package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// InheritFix hands what makes task from a fix to its replacement to: the fix lane with from's place and cause, the
// fix_task of its suspect tests and active ci holds, the lane tasks queued behind it, and from's priority when it
// ranks higher, unless
// from is a learn task (SCENARIOS OA-63, LR-30).
func (t *Tx) InheritFix(ctx context.Context, from, to model.TaskID) error {
	old, err := readTask(ctx, t.tx, from)
	if err != nil {
		return err
	}
	repl, err := readTask(ctx, t.tx, to)
	if err != nil {
		return err
	}
	if old.FixLane {
		if err := t.inheritLane(ctx, old, repl); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`UPDATE suspect_tests SET fix_task = ? WHERE fix_task = ?`,
		`UPDATE holds SET fix_task = ? WHERE fix_task = ? AND lifted_at = 0`,
	} {
		if _, err := t.tx.ExecContext(ctx, q, string(to), string(from)); err != nil {
			return fmt.Errorf("store: move the fix of %q to %q: %w", from, to, err)
		}
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET duplicate_of = CASE WHEN id = ? THEN '' ELSE ? END,
		updated_at = ?, revision = revision + 1 WHERE duplicate_of = ?`, string(to), string(to), toDB(t.now),
		string(from)); err != nil {
		return fmt.Errorf("store: move the duplicates of task %q to %q: %w", from, to, err)
	}
	learned := slices.Contains(old.Labels, model.LabelLearn)
	if !learned && model.PriorityOrder(old.Priority) < model.PriorityOrder(repl.Priority) {
		return t.SetTaskPriority(ctx, to, old.Priority)
	}
	return nil
}

// inheritLane puts repl in the fix lane at old's place unless it already queues earlier, with old's cause.
func (t *Tx) inheritLane(ctx context.Context, old, repl model.Task) error {
	seq := old.FixLaneSeq
	if repl.FixLaneSeq != 0 && (seq == 0 || repl.FixLaneSeq < seq) {
		seq = repl.FixLaneSeq
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET fix_lane = 1, owner_task = MAX(owner_task, ?),
		fix_lane_seq = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`, boolToDB(old.OwnerTask), seq,
		toDB(t.now), string(repl.ID)); err != nil {
		return fmt.Errorf("store: put task %q in the fix lane of %q: %w", repl.ID, old.ID, err)
	}
	if err := t.stampFixLane(ctx, repl.ID); err != nil {
		return err
	}
	c, ok, err := t.FixCause(ctx, old.ID)
	if err != nil || !ok {
		return err
	}
	return t.SetFixCause(ctx, repl.ID, c)
}
