package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// Phaser derives the phase of a task from its stored rows and hears of a phase change the transition table does
// not list; the store refuses that change and fails the write (SCENARIOS RP-45 to RP-49).
type Phaser interface {
	// Derive is the phase of task by its row, its loop state (zero without one) and the stored leases.
	Derive(task model.Task, loop LoopState, leases []Lease) model.TaskPhase
	// Refused is called for a change from -> to that model.CanTransitionPhase refuses, before the write fails.
	Refused(ctx context.Context, task model.TaskID, from, to model.TaskPhase)
}

// PhaseRow is a task with its stored phase and the rows its phase is derived from.
type PhaseRow struct {
	Task   model.Task
	Phase  model.TaskPhase
	Loop   LoopState
	Leases []Lease
}

// SetPhaser makes every write of a task's state, loop state or leases store the phase p derives, in the same
// transaction; nil stores none.
func (s *Store) SetPhaser(p Phaser) {
	if p == nil {
		s.phase.Store(nil)
		return
	}
	s.phase.Store(&p)
}

func (s *Store) phaser() Phaser {
	if p := s.phase.Load(); p != nil {
		return *p
	}
	return nil
}

// touch marks task id for a phase write before the transaction commits.
func (t *Tx) touch(id model.TaskID) {
	if t.phaser != nil && !slices.Contains(t.touched, id) {
		t.touched = append(t.touched, id)
	}
}

// syncPhase stores the phase of task id now, so each state change of a transaction is a phase step of its own,
// and again before the commit.
func (t *Tx) syncPhase(ctx context.Context, id model.TaskID) error {
	if t.phaser == nil {
		return nil
	}
	t.touch(id)
	f, ok := t.flags[id]
	if !ok {
		return syncPhase(ctx, t.tx, t.phaser, id, nil)
	}
	return syncPhase(ctx, t.tx, t.phaser, id, &f)
}

// syncPhases stores the phase of every touched task.
func (t *Tx) syncPhases(ctx context.Context) error {
	for _, id := range t.touched {
		if err := t.syncPhase(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// syncPhase derives and stores the phase of task id through q; flags, when set, are the Merging and Held its
// transaction wrote, which the stored phase does not hold yet. A change the table does not list is refused with an
// error wrapping model.ErrPhaseTransition, which fails the write.
func syncPhase(ctx context.Context, q querier, p Phaser, id model.TaskID, flags *loopFlags) error {
	row, err := readPhaseRow(ctx, q, id)
	if err != nil {
		return err
	}
	if flags != nil {
		row.Loop.Merging, row.Loop.Held = flags.merging, flags.held
	}
	to := p.Derive(row.Task, row.Loop, row.Leases)
	if to == row.Phase {
		return nil
	}
	if row.Phase != "" && !model.CanTransitionPhase(row.Phase, to) {
		p.Refused(ctx, id, row.Phase, to)
		return fmt.Errorf("store: task %q: %w", id, model.PhaseTransitionError(row.Phase, to))
	}
	if _, err := q.ExecContext(ctx, `UPDATE tasks SET phase = ? WHERE id = ?`, string(to), string(id)); err != nil {
		return fmt.Errorf("store: set phase of task %q: %w", id, err)
	}
	return nil
}

// readPhaseRow reads task id with its stored phase, loop state and leases through q.
func readPhaseRow(ctx context.Context, q querier, id model.TaskID) (PhaseRow, error) {
	task, err := readTask(ctx, q, id)
	if err != nil {
		return PhaseRow{}, err
	}
	row := PhaseRow{Task: task}
	var phase string
	if err := q.QueryRowContext(ctx, `SELECT phase FROM tasks WHERE id = ?`, string(id)).Scan(&phase); err != nil {
		return row, fmt.Errorf("store: read phase of task %q: %w", id, err)
	}
	row.Phase = model.TaskPhase(phase)
	row.Loop, err = scanLoop(q.QueryRowContext(ctx, loopSelect+` AND l.task_id = ?`, string(id)))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		row.Loop = LoopState{}
	case err != nil:
		return row, fmt.Errorf("store: read the loop state of task %q: %w", id, err)
	}
	rows, err := q.QueryContext(ctx, `SELECT `+leaseColumns+` FROM leases WHERE task_id = ? ORDER BY kind`,
		string(id))
	if err != nil {
		return row, fmt.Errorf("store: read leases of task %q: %w", id, err)
	}
	if row.Leases, err = scanAll(rows, scanLease); err != nil {
		return row, err
	}
	return row, nil
}

// phaseTx runs fn and stores the phase of the tasks it returns in one transaction, for a lease write outside a Tx
// or a backfill. It is bookkeeping, so the write hook does not see it.
func (s *Store) phaseTx(ctx context.Context, fn func(tx *sql.Tx) ([]model.TaskID, error)) error {
	p := s.phaser()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	ids, err := fn(tx)
	if err == nil {
		err = syncPhasesOf(ctx, tx, p, ids)
	}
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit the task phases: %w", err)
	}
	return nil
}

// syncPhasesOf stores the phase of each task of ids through q.
func syncPhasesOf(ctx context.Context, q querier, p Phaser, ids []model.TaskID) error {
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
		if err := syncPhase(ctx, q, p, id, nil); err != nil {
			return err
		}
	}
	return nil
}

// BackfillPhases stores the derived phase of every task that has none yet (the rows before migration 0098) and
// returns how many it wrote; without a Phaser it writes nothing.
func (s *Store) BackfillPhases(ctx context.Context) (int, error) {
	if s.phaser() == nil {
		return 0, nil
	}
	var n int
	err := s.phaseTx(ctx, func(tx *sql.Tx) ([]model.TaskID, error) {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM tasks WHERE phase = '' ORDER BY id`)
		if err != nil {
			return nil, fmt.Errorf("read tasks without a phase: %w", err)
		}
		ids, err := scanAll(rows, scanTaskID)
		n = len(ids)
		return ids, err
	})
	if err != nil {
		return 0, fmt.Errorf("store: backfill the task phases: %w", err)
	}
	return n, nil
}

// PhaseRows reads every task with its stored phase, loop state and leases in one read, by task ID.
func (s *Store) PhaseRows(ctx context.Context) (out []PhaseRow, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil {
			err = errors.Join(err, fmt.Errorf("store: end the phase read: %w", rbErr))
		}
	}()
	rows, err := tx.QueryContext(ctx, `SELECT id FROM tasks ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: read the task phases: %w", err)
	}
	ids, err := scanAll(rows, scanTaskID)
	if err != nil {
		return nil, fmt.Errorf("store: read the task phases: %w", err)
	}
	out = make([]PhaseRow, 0, len(ids))
	for _, id := range ids {
		row, err := readPhaseRow(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// scanTaskID reads one task ID column.
func scanTaskID(r scanner) (model.TaskID, error) {
	var id string
	err := r.Scan(&id)
	return model.TaskID(id), err
}

// StoredPhase is a task's stored state and phase, read together.
type StoredPhase struct {
	State model.TaskState
	Phase model.TaskPhase
}

// TaskPhases reads the stored state and phase of every task, by task ID; a task the backfill has not reached yet
// has no phase (""), and an unknown stored state or phase is ErrCorrupt.
func (s *Store) TaskPhases(ctx context.Context) (map[model.TaskID]StoredPhase, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, state, phase FROM tasks`)
	if err != nil {
		return nil, fmt.Errorf("store: read the task phases: %w", err)
	}
	type raw struct {
		id           model.TaskID
		state, phase string
	}
	all, err := scanAll(rows, func(r scanner) (raw, error) {
		var v raw
		err := r.Scan(&v.id, &v.state, &v.phase)
		return v, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the task phases: %w", err)
	}
	out := make(map[model.TaskID]StoredPhase, len(all))
	for _, v := range all {
		st, err := model.ParseTaskState(v.state)
		if err != nil {
			return nil, fmt.Errorf("%w: state of task %s: %w", ErrCorrupt, v.id, err)
		}
		sp := StoredPhase{State: st}
		if v.phase != "" {
			if sp.Phase, err = model.ParseTaskPhase(v.phase); err != nil {
				return nil, fmt.Errorf("%w: phase of task %s: %w", ErrCorrupt, v.id, err)
			}
		}
		out[v.id] = sp
	}
	return out, nil
}
