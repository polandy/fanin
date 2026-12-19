package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// statePhaser derives a phase from the task state, a few loop fields and the lease count, or always to when set,
// and records the refused changes it hears.
type statePhaser struct {
	to  model.TaskPhase
	mu  sync.Mutex
	bad []string
}

func (p *statePhaser) Derive(task model.Task, loop LoopState, leases []Lease) model.TaskPhase {
	switch {
	case p.to != "":
		return p.to
	case loop.ReadyHead != "":
		return model.PhaseDone
	case task.State == model.TaskQueued && len(leases) > 0:
		return model.PhaseStarting
	case task.State == model.TaskGating && loop.Merging:
		return model.PhaseMerging
	case task.State == model.TaskGating && loop.Held:
		return model.PhaseMergeLocked
	case task.State == model.TaskGating:
		return model.PhasePROpen
	case task.State == model.TaskRunning:
		return model.PhaseWorking
	case task.State == model.TaskCanceled:
		return model.PhaseCanceled
	}
	return model.PhaseQueued
}

func (p *statePhaser) Refused(_ context.Context, task model.TaskID, from, to model.TaskPhase) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bad = append(p.bad, string(task)+" "+string(from)+" -> "+string(to))
}

func (p *statePhaser) violations() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bad...)
}

func phaseOf(t *testing.T, s *Store, id model.TaskID) model.TaskPhase {
	t.Helper()
	row, err := readPhaseRow(t.Context(), s.db, id)
	if err != nil {
		t.Fatal(err)
	}
	return row.Phase
}

func faultPhase(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), `CREATE TRIGGER fault_phase BEFORE UPDATE OF phase ON tasks
		BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
		t.Fatal(err)
	}
}

// TestRP47PhaseWrites: each write of a state, loop state or lease stores the phase in its transaction, a change
// outside the table fails the write (RP-49), and a phase that cannot be written fails the write (RP-47).
func TestRP47PhaseWrites(t *testing.T) {
	ctx := context.Background()
	lease := LeaseRequest{Project: project, TaskID: "t1", Kind: model.LeasePick, Term: time.Minute}

	t.Run("RP-47_every_input_write_stores_the_phase", func(t *testing.T) {
		s, _ := newStore(t)
		p := &statePhaser{}
		s.SetPhaser(p)
		createTasks(t, s, "t1")
		l, err := s.TakeLease(ctx, lease)
		if err != nil {
			t.Fatal(err)
		}
		if got := phaseOf(t, s, "t1"); got != model.PhaseStarting {
			t.Fatalf("phase with a lease = %q, want starting", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.EndLease(ctx, l)
			return err
		})
		if got := phaseOf(t, s, "t1"); got != model.PhaseQueued {
			t.Fatalf("phase after Tx.EndLease = %q, want queued", got)
		}
		if _, err := s.TakeLease(ctx, lease); err != nil {
			t.Fatal(err)
		}
		if n, err := s.DropLeases(ctx, project); err != nil || n != 1 {
			t.Fatalf("DropLeases = %d, %v; want 1, nil", n, err)
		}
		if got := phaseOf(t, s, "t1"); got != model.PhaseQueued {
			t.Fatalf("phase after DropLeases = %q, want queued", got)
		}
		// queued -> pr_open within one transaction is two steps: queued -> working -> pr_open.
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "t1", model.TaskGating, "")
		})
		if got, bad := phaseOf(t, s, "t1"), p.violations(); got != model.PhasePROpen || len(bad) != 0 {
			t.Fatalf("phase = %q, violations %v; want pr_open and none", got, bad)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t1", Held: true})
		})
		if got := phaseOf(t, s, "t1"); got != model.PhaseMergeLocked {
			t.Fatalf("phase with a held merge = %q, want merge_locked", got)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.DropLoopState(ctx, "t1") })
		if got := phaseOf(t, s, "t1"); got != model.PhasePROpen {
			t.Fatalf("phase after the loop drop = %q, want pr_open", got)
		}
		// A rolled back change reports nothing.
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskCanceled, ""); err != nil {
				return err
			}
			return ErrInvalid
		}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Transition = %v, want ErrInvalid", err)
		}
		if bad := p.violations(); len(bad) != 0 {
			t.Fatalf("violations after a rollback = %v, want none", bad)
		}
		createTasks(t, s, "t2")
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t2", ReadyHead: "h1"})
		})
		if !errors.Is(err, model.ErrPhaseTransition) {
			t.Fatalf("a write outside the table = %v, want ErrPhaseTransition", err)
		}
		if got := phaseOf(t, s, "t2"); got != model.PhaseQueued {
			t.Fatalf("phase after a refused write = %q, want queued", got)
		}
		if diff := cmp.Diff([]string{"t2 queued -> done"}, p.violations()); diff != "" {
			t.Fatalf("refused changes (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-49_a_change_outside_the_table_fails_every_write_kind", func(t *testing.T) {
		s, _ := newStore(t)
		s.SetPhaser(&statePhaser{})
		createTasks(t, s, "t1", "t2")
		l, err := s.TakeLease(ctx, lease)
		if err != nil {
			t.Fatal(err)
		}
		p := &statePhaser{to: model.PhaseMerging}
		s.SetPhaser(p)
		if _, err := s.EndLease(ctx, l); !errors.Is(err, model.ErrPhaseTransition) {
			t.Fatalf("EndLease = %v, want ErrPhaseTransition", err)
		}
		if _, err := s.DropLeases(ctx, project); !errors.Is(err, model.ErrPhaseTransition) {
			t.Fatalf("DropLeases = %v, want ErrPhaseTransition", err)
		}
		if held, err := s.HasLease(ctx, "t1", model.LeasePick); err != nil || !held {
			t.Fatalf("HasLease after the refused ends = %v, %v; want the lease kept", held, err)
		}
		take := lease
		take.TaskID = "t2"
		if _, err := s.TakeLease(ctx, take); !errors.Is(err, model.ErrPhaseTransition) {
			t.Fatalf("TakeLease = %v, want ErrPhaseTransition", err)
		}
		if held, err := s.HasLease(ctx, "t2", model.LeasePick); err != nil || held {
			t.Fatalf("HasLease after a refused take = %v, %v; want none", held, err)
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t2", model.TaskRunning, "")
		}); !errors.Is(err, model.ErrPhaseTransition) {
			t.Fatalf("SetTaskState = %v, want ErrPhaseTransition", err)
		}
		if got := phaseOf(t, s, "t2"); got != model.PhaseQueued {
			t.Fatalf("phase of t2 = %q, want queued", got)
		}
		want := []string{"t1 starting -> merging", "t1 starting -> merging", "t2 queued -> merging",
			"t2 queued -> merging"}
		if diff := cmp.Diff(want, p.violations()); diff != "" {
			t.Fatalf("refused changes (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-47_without_a_phaser_no_phase_is_written", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		if _, err := s.TakeLease(ctx, lease); err != nil {
			t.Fatal(err)
		}
		if n, err := s.DropLeases(ctx, project); err != nil || n != 1 {
			t.Fatalf("DropLeases = %d, %v; want 1, nil", n, err)
		}
		if got := phaseOf(t, s, "t1"); got != "" {
			t.Fatalf("phase without a phaser = %q, want none", got)
		}
	})

	t.Run("RP-47_an_unwritable_phase_fails_the_write", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3")
		s.SetPhaser(&statePhaser{})
		if n, err := s.BackfillPhases(ctx); err != nil || n != 3 {
			t.Fatalf("BackfillPhases = %d, %v; want 3, nil", n, err)
		}
		l, err := s.TakeLease(ctx, lease)
		if err != nil {
			t.Fatal(err)
		}
		other := lease
		other.TaskID = "t3"
		if _, err := s.TakeLease(ctx, other); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE tasks SET phase = '' WHERE id = 't2'`); err != nil {
			t.Fatal(err)
		}
		faultPhase(t, s)
		if _, err := s.EndLease(ctx, l); err == nil {
			t.Fatal("EndLease with an unwritable phase = nil, want an error")
		}
		if held, err := s.HasLease(ctx, "t1", model.LeasePick); err != nil || !held {
			t.Fatalf("HasLease after a failed end = %v, %v; want the lease kept", held, err)
		}
		take := lease
		take.TaskID = "t2"
		if _, err := s.TakeLease(ctx, take); err == nil {
			t.Fatal("TakeLease with an unwritable phase = nil, want an error")
		}
		if held, err := s.HasLease(ctx, "t2", model.LeasePick); err != nil || held {
			t.Fatalf("HasLease after a failed take = %v, %v; want false", held, err)
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
		}); err == nil {
			t.Fatal("SetTaskState with an unwritable phase = nil, want an error")
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetLoopState(ctx, LoopState{TaskID: "t1", Held: true})
		}); err != nil {
			t.Fatalf("a loop write that keeps the phase = %v, want nil", err)
		}
		if _, err := s.DropLeases(ctx, project); err == nil {
			t.Fatal("DropLeases with an unwritable phase = nil, want an error")
		}
		if _, err := s.BackfillPhases(ctx); err == nil {
			t.Fatal("BackfillPhases with an unwritable phase = nil, want an error")
		}
	})

	t.Run("RP-47_an_unreadable_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		s.SetPhaser(&statePhaser{})
		if _, err := s.db.ExecContext(ctx, `UPDATE task_loop SET has_loop = 1, gate_state = 'not json'
			WHERE task_id = 't1'`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PhaseRows(ctx); err == nil {
			t.Fatal("PhaseRows with a corrupt loop row = nil, want an error")
		}
		if err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
		}); err == nil {
			t.Fatal("a state write with a corrupt loop row = nil, want an error")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PhaseRows(ctx); err == nil {
			t.Fatal("PhaseRows on a closed store = nil, want an error")
		}
		if _, err := s.BackfillPhases(ctx); err == nil {
			t.Fatal("BackfillPhases on a closed store = nil, want an error")
		}
		if _, err := s.DropLeases(ctx, project); err == nil {
			t.Fatal("DropLeases on a closed store = nil, want an error")
		}
	})
}

// TestRP50TaskPhases: the restart reads each task's state and phase together; an unknown one is ErrCorrupt (RP-50).
func TestRP50TaskPhases(t *testing.T) {
	ctx := context.Background()
	t.Run("RP-50_state_and_phase_are_read_together_and_never_guessed", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		s.SetPhaser(&statePhaser{})
		createTasks(t, s, "t2")
		got, err := s.TaskPhases(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want := map[model.TaskID]StoredPhase{"t1": {State: model.TaskQueued}, "t2": {State: model.TaskQueued,
			Phase: model.PhaseQueued}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("TaskPhases (-want +got):\n%s", diff)
		}
		for _, stmt := range []string{`UPDATE tasks SET phase = 'drifting' WHERE id = 't2'`,
			`UPDATE tasks SET phase = '', state = 'drifting' WHERE id = 't2'`} {
			if _, err := s.db.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
			if _, err := s.TaskPhases(ctx); !errors.Is(err, ErrCorrupt) {
				t.Errorf("TaskPhases after %q = %v, want ErrCorrupt", stmt, err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TaskPhases(ctx); err == nil {
			t.Error("TaskPhases on a closed store = nil, want an error")
		}
	})
}
