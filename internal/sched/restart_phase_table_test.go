package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// beforeResume is the restart's case analysis before the stored phase drove it, by task state and loop state: the
// oracle each phase's resume function must match (SCENARIOS RP-50).
func beforeResume(state model.TaskState, l store.LoopState, armed bool) resumeAction {
	switch state {
	case model.TaskRunning:
		return resumeTakeResult
	case model.TaskNeedsOwner:
		return resumeOwnerWait
	case model.TaskPostMerge:
		return resumeHookEnd
	case model.TaskGating:
		switch {
		case l.Merging:
			return resumeMergeAgain
		case l.Held:
			return resumeHeldMerge
		case l.Phase != "" && !armed:
			return resumeGateRead
		case l.Phase == "" && l.Gate == nil && !l.GoStands:
			return resumeFirstRead
		case armed:
			return resumeGateTimer
		}
		return resumeGateRead
	}
	return resumeNothing
}

// phaseFixture is the stored rows of one task in one phase.
type phaseFixture struct {
	phase model.TaskPhase
	state model.TaskState
	loop  store.LoopState
	lease model.LeaseKind
	want  resumeAction
}

// phaseFixtures holds one fixture per task phase, with the action the restart takes without an armed gate timer.
var phaseFixtures = []phaseFixture{
	{phase: model.PhaseBacklog, state: model.TaskBacklog, want: resumeNothing},
	{phase: model.PhaseQueued, state: model.TaskQueued, want: resumeNothing},
	{phase: model.PhaseStarting, state: model.TaskQueued, lease: model.LeasePick, want: resumeNothing},
	{phase: model.PhaseWorking, state: model.TaskRunning, want: resumeTakeResult},
	{phase: model.PhaseGateFix, state: model.TaskRunning, loop: store.LoopState{GatedHead: headFirst},
		want: resumeTakeResult},
	{phase: model.PhaseWaitingOwner, state: model.TaskNeedsOwner, want: resumeOwnerWait},
	{phase: model.PhasePROpen, state: model.TaskGating, want: resumeFirstRead},
	{phase: model.PhaseGateWaitCI, state: model.TaskGating, loop: store.LoopState{Gate: json.RawMessage(`{}`)},
		want: resumeGateRead},
	{phase: model.PhaseGateReview, state: model.TaskGating, loop: store.LoopState{ReviewHead: headFirst},
		lease: model.LeaseReview, want: resumeFirstRead},
	{phase: model.PhaseGateReady, state: model.TaskGating, loop: store.LoopState{Phase: loopChecking},
		want: resumeGateRead},
	{phase: model.PhaseWaitingGo, state: model.TaskGating, loop: store.LoopState{ReadyHead: headFirst},
		want: resumeFirstRead},
	{phase: model.PhaseMergeLocked, state: model.TaskGating, loop: store.LoopState{Held: true},
		want: resumeHeldMerge},
	{phase: model.PhaseMerging, state: model.TaskGating, loop: store.LoopState{Merging: true}, want: resumeMergeAgain},
	{phase: model.PhaseMergeHook, state: model.TaskPostMerge, lease: model.LeaseMerge, want: resumeHookEnd},
	{phase: model.PhasePostMerge, state: model.TaskPostMerge, want: resumeHookEnd},
	{phase: model.PhasePaused, state: model.TaskPaused, want: resumeNothing},
	{phase: model.PhaseDone, state: model.TaskDone, want: resumeNothing},
	{phase: model.PhaseFailed, state: model.TaskFailed, want: resumeNothing},
	{phase: model.PhaseCanceled, state: model.TaskCanceled, want: resumeNothing},
}

// seedPhase writes fixture f as task id through st, whose phaser stores the phase of each write.
func seedPhase(t *testing.T, st *store.Store, id model.TaskID, f phaseFixture) {
	t.Helper()
	ctx := t.Context()
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "t", Shape: model.ShapePR,
			State: f.state}); err != nil {
			return err
		}
		if emptyLoop(f.loop) {
			return nil
		}
		l := f.loop
		l.TaskID = id
		return tx.SetLoopState(ctx, l)
	}); err != nil {
		t.Fatal(err)
	}
	if f.lease == "" {
		return
	}
	if _, err := st.TakeLease(ctx, store.LeaseRequest{Project: projAlpha, TaskID: id, Kind: f.lease,
		Term: time.Hour}); err != nil {
		t.Fatal(err)
	}
}

// see SCENARIOS RP-50
func TestRP50RestartResumesEveryPhase(t *testing.T) {
	parallel(t)
	t.Run("RP-50_one_fixture_per_phase_resumes_to_the_action_of_before", func(t *testing.T) {
		var phases []model.TaskPhase
		for _, f := range phaseFixtures {
			phases = append(phases, f.phase)
		}
		if diff := cmp.Diff(model.AllTaskPhases, phases); diff != "" {
			t.Fatalf("fixtures are not one per phase (-want +got):\n%s", diff)
		}
		for _, p := range model.AllTaskPhases {
			if phaseResumes[p] == nil {
				t.Errorf("phase %s has no resume function", p)
			}
		}
		st := phaseStore(t, &metrics.Loop{})
		for _, f := range phaseFixtures {
			t.Run(string(f.phase), func(t *testing.T) {
				id := model.TaskID("p-" + string(f.phase))
				seedPhase(t, st, id, f)
				stored, err := st.TaskPhases(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				got := stored[id]
				if got.Phase != f.phase || got.State != f.state {
					t.Fatalf("stored = %+v, want phase %s in state %s", got, f.phase, f.state)
				}
				for _, armed := range []bool{false, true} {
					act, err := planResume(resumeRow{phase: got.Phase, loop: f.loop, gateArmed: armed})
					if err != nil {
						t.Fatal(err)
					}
					if before := beforeResume(f.state, f.loop, armed); act != before {
						t.Errorf("armed=%t: action = %s, want %s as before", armed, act, before)
					}
					if !armed && act != f.want {
						t.Errorf("action = %s, want %s", act, f.want)
					}
				}
			})
		}
	})

	t.Run("RP-50_the_gate_variants_of_a_waiting_go_and_a_ready_gate_match_before", func(t *testing.T) {
		for _, c := range []struct {
			phase model.TaskPhase
			loop  store.LoopState
		}{
			{model.PhaseWaitingGo, store.LoopState{ReadyHead: headFirst, Phase: loopReading}},
			{model.PhaseWaitingGo, store.LoopState{ReadyHead: headFirst, Gate: json.RawMessage(`{}`)}},
			{model.PhaseGateReady, store.LoopState{ReadyHead: headFirst, GoStands: true}},
			{model.PhaseGateWaitCI, store.LoopState{GoStands: true}},
			{model.PhaseGateWaitCI, store.LoopState{Phase: loopReading}},
		} {
			if d := DerivePhase(model.Task{State: model.TaskGating}, c.loop, nil); d != c.phase {
				t.Fatalf("fixture %+v derives %s, want %s", c.loop, d, c.phase)
			}
			for _, armed := range []bool{false, true} {
				act, err := planResume(resumeRow{phase: c.phase, loop: c.loop, gateArmed: armed})
				if err != nil {
					t.Fatal(err)
				}
				if before := beforeResume(model.TaskGating, c.loop, armed); act != before {
					t.Errorf("%s %+v armed=%t: action = %s, want %s as before", c.phase, c.loop, armed, act, before)
				}
			}
		}
	})

	t.Run("RP-50_a_phase_of_another_state_or_an_unknown_phase_fails_the_resume", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := loopSched(t, h.st, h.clk)
		task := model.Task{ID: "a1", Project: projAlpha, State: model.TaskRunning}
		err := s.resumeTask(t.Context(), h.cfg.Projects[0], task, resumeRow{phase: model.PhasePROpen})
		if !errors.Is(err, ErrPhaseMismatch) || !strings.Contains(err.Error(), `"pr_open"`) {
			t.Errorf("resumeTask with a gating phase on a running task = %v, want ErrPhaseMismatch naming it", err)
		}
		if _, err := planResume(resumeRow{phase: "drifting"}); !errors.Is(err, ErrPhaseMismatch) {
			t.Errorf("planResume of an unknown phase = %v, want ErrPhaseMismatch", err)
		}
	})

	t.Run("RP-50_an_unreadable_stored_phase_fails_the_resume", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		h.addTask(ownerTask("a1"))
		rawSQL(t, h.path, `UPDATE tasks SET phase = 'drifting' WHERE id = 'a1'`)
		tasks, err := h.st.OpenTasks(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := loopSched(t, h.st, h.clk).resumeLoop(t.Context(), tasks, nil); !errors.Is(err, store.ErrCorrupt) {
			t.Errorf("resumeLoop with an unknown stored phase = %v, want ErrCorrupt", err)
		}
		rawSQL(t, h.path, `UPDATE tasks SET phase = '', state = 'drifting' WHERE id = 'a1'`)
		if _, err := h.st.TaskPhases(t.Context()); !errors.Is(err, store.ErrCorrupt) {
			t.Errorf("TaskPhases with an unknown stored state = %v, want ErrCorrupt", err)
		}
	})
}

// rawSQL runs stmt on the store file past the store, without deriving the phases again.
func rawSQL(t *testing.T, path, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), stmt)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

// refusingPhaser derives like the scheduler's phaser, except that a task in state derives to the phase to.
type refusingPhaser struct {
	phaser
	state model.TaskState
	to    model.TaskPhase
}

func (p refusingPhaser) Derive(task model.Task, loop store.LoopState, leases []store.Lease) model.TaskPhase {
	if task.State == p.state {
		return p.to
	}
	return p.phaser.Derive(task, loop, leases)
}

// see SCENARIOS RP-49
func TestRP49RefusedPhaseFailsTheStep(t *testing.T) {
	parallel(t)
	t.Run("RP-49_a_transition_outside_the_table_fails_the_step_retries_and_quarantines_the_event", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		// working -> backlog is not in the table: the result's move to gating is refused on every attempt.
		h.st.SetPhaser(refusingPhaser{phaser: phaser{stats: h.stats}, state: model.TaskGating, to: model.PhaseBacklog})
		h.report(run, donePR)
		for n := 1; n < EventAttempts; n++ {
			h.until(func() bool { return h.failures() >= n })
			if got := h.task("a1").State; got != model.TaskRunning {
				t.Fatalf("task = %s after %d failures, want running: the refused write rolled back", got, n)
			}
			h.clk.Advance(RetryAfter)
		}
		h.until(h.hasEvent("a1", model.EventQuarantined))
		got := h.events("a1", model.EventQuarantined)
		if len(got) != 1 || !strings.Contains(got[0], string(model.EventResultReported)) ||
			!strings.Contains(got[0], `phase "working" -> "backlog"`) {
			t.Errorf("quarantine events = %q, want one naming the result and the refused transition", got)
		}
		if !strings.Contains(h.logs.String(), model.ErrPhaseTransition.Error()) {
			t.Errorf("log lacks the refused transition:\n%s", h.logs.String())
		}
		if n := h.stats.PhaseViolations(); n < EventAttempts {
			t.Errorf("refused transitions = %d, want at least %d (one per attempt)", n, EventAttempts)
		}
		if got := h.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want running", got)
		}
	})
}

// see SCENARIOS RP-51
func TestRP51GoWhileDownWithoutTheEventLog(t *testing.T) {
	parallel(t)
	// goDown gives a go for head while fanind is down and before the cursor, prunes the go event and restarts.
	goDown := func(t *testing.T, head string) *mergeRig {
		t.Helper()
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.quiet()
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: "a1",
				Detail: "owner go: merge", Attrs: model.Attrs{model.AttrHead: head}})
			return err
		})
		rawSQL(t, r.path, `UPDATE event_cursors SET seq = (SELECT MAX(seq) FROM events)`)
		rawSQL(t, r.path, `DELETE FROM events WHERE type_id = (SELECT id FROM event_types WHERE name = 'owner_go')`)
		r.restartWith(func(*fakeRuntime) {})
		return r
	}

	t.Run("RP-51_a_go_for_the_ready_head_merges_it", func(t *testing.T) {
		r := goDown(t, greenPR().HeadSHA)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("RP-51_a_go_for_an_older_head_is_refused_without_its_event", func(t *testing.T) {
		r := goDown(t, headSecond)
		r.until(r.logged("sched: go refused"))
		r.quiet()
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none: the go was for an older head", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want gating", got)
		}
	})
}
