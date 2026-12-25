package sched

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestRP46DerivePhaseRestartCases maps each case of sched.md's restart analysis to its phase (SCENARIOS RP-46).
// see SCENARIOS RP-46
func TestRP46DerivePhaseRestartCases(t *testing.T) {
	const id model.TaskID = "t1"
	lease := func(kind model.LeaseKind) []store.Lease { return []store.Lease{{TaskID: id, Kind: kind}} }
	gateState := json.RawMessage(`{"Waits":1}`)
	cases := []struct {
		name   string
		state  model.TaskState
		loop   store.LoopState
		leases []store.Lease
		want   model.TaskPhase
	}{
		{"backlog idea", model.TaskBacklog, store.LoopState{}, nil, model.PhaseBacklog},
		{"queued, picker still running", model.TaskQueued, store.LoopState{}, lease(model.LeasePick), model.PhaseStarting},
		{"queued, run never started (SP-20)", model.TaskQueued, store.LoopState{}, nil, model.PhaseQueued},
		{"running keeps its run (SP-10)", model.TaskRunning, store.LoopState{}, nil, model.PhaseWorking},
		{"running with a result not taken", model.TaskRunning, store.LoopState{}, nil, model.PhaseWorking},
		{"running a fix round on a gated PR", model.TaskRunning, store.LoopState{GatedHead: "h1"}, nil, model.PhaseGateFix},
		{"needs_owner, question open (RP-3)", model.TaskNeedsOwner, store.LoopState{}, nil, model.PhaseWaitingOwner},
		{"gating with merging", model.TaskGating, store.LoopState{Merging: true, Gate: gateState}, nil, model.PhaseMerging},
		{"gating, a merge lease alone is no merge in flight (RP-52)", model.TaskGating, store.LoopState{}, lease(model.LeaseMerge), model.PhasePROpen},
		{"gating with a held merge", model.TaskGating, store.LoopState{Held: true}, nil, model.PhaseMergeLocked},
		{"gating in phase reading", model.TaskGating, store.LoopState{Phase: loopReading}, nil, model.PhaseGateWaitCI},
		{"gating in phase checking", model.TaskGating, store.LoopState{Phase: loopChecking}, nil, model.PhaseGateReady},
		{"gating, pre-go lease held", model.TaskGating, store.LoopState{ReadyHead: "h1"}, lease(model.LeasePreGo), model.PhaseGateReady},
		{"gating, gate state without a phase (RP-4)", model.TaskGating, store.LoopState{Gate: gateState}, nil, model.PhaseGateWaitCI},
		{"gating, standing go without a timer", model.TaskGating, store.LoopState{GoStands: true}, nil, model.PhaseGateWaitCI},
		{"gating with a review in flight (RP-5)", model.TaskGating, store.LoopState{Gate: gateState}, lease(model.LeaseReview), model.PhaseGateReview},
		{"gating, asked head waits for the go", model.TaskGating, store.LoopState{AskedHead: "h1"}, nil, model.PhaseWaitingGo},
		{"gating, ready head waits for the go", model.TaskGating, store.LoopState{ReadyHead: "h1"}, nil, model.PhaseWaitingGo},
		{"gating, ready head with the go standing", model.TaskGating, store.LoopState{ReadyHead: "h1", GoStands: true, GoHead: "h1"}, nil, model.PhaseGateReady},
		{"gating, nothing in flight, go while down (MG-12)", model.TaskGating, store.LoopState{}, nil, model.PhasePROpen},
		{"gating, first gate read cut off", model.TaskGating, store.LoopState{GatedHead: "h1"}, nil, model.PhasePROpen},
		{"post_merge, hook running (RP-26)", model.TaskPostMerge, store.LoopState{}, lease(model.LeaseMerge), model.PhaseMergeHook},
		{"post_merge, hook finished or never started", model.TaskPostMerge, store.LoopState{}, nil, model.PhasePostMerge},
		{"owner paused it", model.TaskPaused, store.LoopState{}, nil, model.PhasePaused},
		{"merged and ended", model.TaskDone, store.LoopState{}, nil, model.PhaseDone},
		{"ended in an error", model.TaskFailed, store.LoopState{}, nil, model.PhaseFailed},
		{"the owner canceled it", model.TaskCanceled, store.LoopState{}, nil, model.PhaseCanceled},
		{"another task's lease does not count", model.TaskQueued, store.LoopState{},
			[]store.Lease{{TaskID: "other", Kind: model.LeasePick}}, model.PhaseQueued},
		{"unknown state has no phase", model.TaskState("bogus"), store.LoopState{}, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := DerivePhase(model.Task{ID: id, State: c.state}, c.loop, c.leases)
			if got != c.want {
				t.Fatalf("DerivePhase = %q, want %q", got, c.want)
			}
			if got != "" && got.State() != c.state {
				t.Errorf("phase %q belongs to state %q, not the task's %q", got, got.State(), c.state)
			}
		})
	}
}

// phaseStore opens a store seeded from the migrated template with the scheduler's phaser installed.
func phaseStore(t *testing.T, stats *metrics.Loop) *store.Store {
	t.Helper()
	h := newHarness(t, testConfig())
	h.st.SetPhaser(phaser{stats: stats})
	return h.st
}

// storedPhase reads the stored phase of task id.
func storedPhase(t *testing.T, st *store.Store, id model.TaskID) model.TaskPhase {
	t.Helper()
	rows, err := st.PhaseRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Task.ID == id {
			return r.Phase
		}
	}
	t.Fatalf("no task %s", id)
	return ""
}

// TestRP47ShadowWriteStoresAndFlagsPhase: every state, loop state and lease write stores the derived phase in its
// transaction; a change outside the table fails the write, rolls it back and is counted (SCENARIOS RP-47, RP-49).
// see SCENARIOS RP-47, RP-49
func TestRP47ShadowWriteStoresAndFlagsPhase(t *testing.T) {
	stats := &metrics.Loop{}
	st := phaseStore(t, stats)
	ctx := t.Context()
	const id model.TaskID = "t1"
	tx := func(fn func(ctx context.Context, tx *store.Tx) error) {
		t.Helper()
		if err := st.Transition(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	var seen []model.TaskPhase
	step := func() {
		t.Helper()
		seen = append(seen, storedPhase(t, st, id))
	}
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "t", Shape: model.ShapePR})
	})
	step()
	pick, err := st.TakeLease(ctx, store.LeaseRequest{Project: projAlpha, TaskID: id, Kind: model.LeasePick, Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	step()
	if _, err := st.EndLease(ctx, pick); err != nil {
		t.Fatal(err)
	}
	step()
	tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, id, model.TaskGating, "")
	})
	step()
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLoopState(ctx, store.LoopState{TaskID: id, ReadyHead: "h1"})
	})
	step()
	if stats.PhaseViolations() != 0 {
		t.Fatalf("legal moves counted %d refused transitions", stats.PhaseViolations())
	}
	want := []model.TaskPhase{model.PhaseQueued, model.PhaseStarting, model.PhaseQueued, model.PhasePROpen,
		model.PhaseWaitingGo}
	if diff := cmp.Diff(want, seen); diff != "" {
		t.Fatalf("stored phases (-want +got):\n%s", diff)
	}

	merge, err := st.TakeLease(ctx, store.LeaseRequest{Project: projAlpha, TaskID: id, Kind: model.LeaseMerge, Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if got := storedPhase(t, st, id); got != model.PhaseWaitingGo {
		t.Fatalf("phase with the merge lease alone = %q, want %q (RP-52)", got, model.PhaseWaitingGo)
	}
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLoopState(ctx, store.LoopState{TaskID: id, ReadyHead: "h1", Merging: true})
	})
	if got := storedPhase(t, st, id); got != model.PhaseMerging {
		t.Fatalf("phase with the merge in flight = %q, want %q", got, model.PhaseMerging)
	}
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.DropLoopState(ctx, id)
	})
	if got := storedPhase(t, st, id); got != model.PhasePROpen {
		t.Fatalf("phase after the loop drop = %q, want %q", got, model.PhasePROpen)
	}
	if _, err := st.EndLease(ctx, merge); err != nil {
		t.Fatal(err)
	}
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLoopState(ctx, store.LoopState{TaskID: id, Held: true})
	})
	if _, err := st.TakeLease(ctx, store.LeaseRequest{Project: projAlpha, TaskID: id, Kind: model.LeaseMerge, Term: time.Minute}); err != nil {
		t.Fatal(err)
	}
	// The held merge starts again: the loop clears the hold and marks the merge in flight.
	tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLoopState(ctx, store.LoopState{TaskID: id, Merging: true})
	})
	before := stats.PhaseViolations()
	tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.DropLoopState(ctx, id); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, id, model.TaskPostMerge, "")
	})
	if got := storedPhase(t, st, id); got != model.PhaseMergeHook {
		t.Fatalf("phase = %q, want %q", got, model.PhaseMergeHook)
	}
	if before != 0 || stats.PhaseViolations() != 0 {
		t.Fatalf("legal merge moves counted %d refused transitions", stats.PhaseViolations())
	}
	if _, err := st.DropLeases(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if got := storedPhase(t, st, id); got != model.PhasePostMerge {
		t.Fatalf("phase after the lease drop = %q, want %q", got, model.PhasePostMerge)
	}
	// A held merge back on a merged task: post_merge -> merge_locked is not in the table, so the write fails.
	err = st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetLoopState(ctx, store.LoopState{TaskID: id, Held: true}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, id, model.TaskGating, "")
	})
	if !errors.Is(err, model.ErrPhaseTransition) || !strings.Contains(err.Error(), `"post_merge" -> "merge_locked"`) {
		t.Fatalf("refused write = %v, want ErrPhaseTransition naming post_merge -> merge_locked", err)
	}
	if got := storedPhase(t, st, id); got != model.PhasePostMerge {
		t.Fatalf("phase after the refused write = %q, want %q", got, model.PhasePostMerge)
	}
	task, err := st.Task(ctx, id)
	if err != nil || task.State != model.TaskPostMerge {
		t.Fatalf("task after the refused write = %s, %v; want post_merge, rolled back", task.State, err)
	}
	if n := stats.PhaseViolations(); n != 1 {
		t.Fatalf("refused transitions = %d, want 1 (post_merge -> merge_locked)", n)
	}
}

// TestRP46BackfillStoresDerivedPhase: a task stored without a phase (a row before migration 0098) gets the phase
// DerivePhase gives on the scheduler's start, and nothing without a Phaser (SCENARIOS RP-46).
// see SCENARIOS RP-46
func TestRP46BackfillStoresDerivedPhase(t *testing.T) {
	h := newHarness(t, testConfig())
	ctx := t.Context()
	if err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Shape: model.ShapePR,
			State: model.TaskNeedsOwner}); err != nil {
			return err
		}
		return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "t", Shape: model.ShapePR,
			State: model.TaskBacklog})
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := h.st.BackfillPhases(ctx); err != nil || n != 0 {
		t.Fatalf("backfill without a phaser = %d, %v; want 0, nil", n, err)
	}
	if got := storedPhase(t, h.st, "t1"); got != "" {
		t.Fatalf("phase without a phaser = %q, want none", got)
	}
	h.st.SetPhaser(phaser{stats: h.stats})
	n, err := h.st.BackfillPhases(ctx)
	if err != nil || n != 2 {
		t.Fatalf("backfill = %d, %v; want 2, nil", n, err)
	}
	for id, want := range map[model.TaskID]model.TaskPhase{"t1": model.PhaseWaitingOwner, "t2": model.PhaseBacklog} {
		if got := storedPhase(t, h.st, id); got != want {
			t.Errorf("backfilled phase of %s = %q, want %q", id, got, want)
		}
	}
	if n, err := h.st.BackfillPhases(ctx); err != nil || n != 0 {
		t.Fatalf("second backfill = %d, %v; want 0, nil", n, err)
	}
	h.st.SetPhaser(nil)
	if n, err := h.st.BackfillPhases(ctx); err != nil || n != 0 {
		t.Fatalf("backfill after SetPhaser(nil) = %d, %v; want 0, nil", n, err)
	}
	if h.stats.PhaseViolations() != 0 {
		t.Fatalf("backfill counted %d violations", h.stats.PhaseViolations())
	}
}

// fixedPhaser stores one phase for every task, whatever its rows say.
type fixedPhaser model.TaskPhase

func (f fixedPhaser) Derive(model.Task, store.LoopState, []store.Lease) model.TaskPhase {
	return model.TaskPhase(f)
}

func (fixedPhaser) Refused(context.Context, model.TaskID, model.TaskPhase, model.TaskPhase) {}
