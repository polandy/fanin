package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// blockingMerger logs each merge; the first one leaves the forge answering after, signals in and waits for its
// ctx to end, as a merge cut off by a stop does.
type blockingMerger struct {
	log   *mergeLog
	f     *fakeForge
	after forge.PR
	in    chan struct{}
	mu    sync.Mutex
	calls int
	heads []string
}

func (m *blockingMerger) boundHeads() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.heads)
}

func (m *blockingMerger) Merge(ctx context.Context, _ config.Project, pr int, head string) error {
	if head == "" {
		return fmt.Errorf("%w: PR #%d", forge.ErrNoHead, pr)
	}
	m.mu.Lock()
	m.calls++
	m.heads = append(m.heads, head)
	first := m.calls == 1
	m.mu.Unlock()
	m.log.add("merge #" + strconv.Itoa(pr))
	if !first {
		return nil
	}
	m.f.answer(m.after)
	m.in <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

func mergedPR() forge.PR {
	pr := greenPR()
	pr.State = forge.StateMerged
	return pr
}

// loopOf is the stored loop state of id, the zero value when it has none.
func (r *mergeRig) loopOf(id model.TaskID) store.LoopState {
	r.t.Helper()
	all, err := r.st.LoopStates(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	for _, l := range all {
		if l.TaskID == id {
			return l
		}
	}
	return store.LoopState{}
}

// noSecondWorker checks that the scheduler after the restart started no worker.
func (r *mergeRig) noSecondWorker() {
	r.t.Helper()
	r.quiet()
	if n := len(r.rt.starts()); n != 0 {
		r.t.Errorf("starts after the restart = %d, want none", n)
	}
}

// see SCENARIOS SP-18
func TestRestart(t *testing.T) {
	parallel(t)
	t.Run("SP-18_a_running_task_keeps_its_worker_and_merges_once", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.restart()
		r.noSecondWorker()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("SP-18_gating_with_pending_checks_keeps_the_waits_used", func(t *testing.T) {
		end := func(t *testing.T, restart bool) (model.TaskState, string) {
			cfg := mergeConfig()
			cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
			r := prRig(t, cfg, pendingPR())
			r.start()
			run := r.startPR("a1", "")
			r.report(run, donePR)
			r.until(func() bool { return r.loopOf("a1").Gate != nil })
			if restart {
				r.restart()
				r.noSecondWorker()
			}
			r.advance(30 * time.Minute)
			r.until(func() bool {
				due, ok := r.timers("a1")[gate.TimerWait]
				return r.task("a1").State != model.TaskGating || ok && due.After(r.clk.Now())
			})
			return r.task("a1").State, r.lastDetail("a1")
		}
		wantState, wantDetail := end(t, false)
		gotState, gotDetail := end(t, true)
		if gotState != wantState || gotDetail != wantDetail {
			t.Errorf("after a restart the task is %s %q, want %s %q as without it", gotState, gotDetail, wantState,
				wantDetail)
		}
	})

	t.Run("SP-18_gating_with_a_review_in_flight_reviews_once_more_and_merges_once", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.hold, rv.held = make(chan struct{}), make(chan struct{}, 1)
		defer close(rv.hold)
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.await(rv.held)
		r.restart()
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headFirst, headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("reviewed heads (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("SP-18_a_held_merge_stays_held_and_merges_once_on_the_lift", func(t *testing.T) {
		for _, lift := range []string{"after the restart", "while fanind is down"} {
			t.Run(lift, func(t *testing.T) {
				r := newMergeRig(t, mergeConfig())
				r.start()
				r.ready("a1", prNumber)
				var id string
				r.tx(func(ctx context.Context, tx *store.Tx) error {
					var err error
					id, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "deploy"})
					return err
				})
				r.goMerge("a1")
				r.until(func() bool { return r.loopOf("a1").Held })
				if lift == "while fanind is down" {
					r.stop()
					if err := r.owner().LiftHold(t.Context(), id); err != nil {
						t.Fatal(err)
					}
					r.restartWith(func(*fakeRuntime) {})
				} else {
					r.restart()
					if got := r.log.all(); len(got) != 0 {
						t.Fatalf("merges before the lift = %v, want none", got)
					}
					if err := r.owner().LiftHold(t.Context(), id); err != nil {
						t.Fatal(err)
					}
				}
				r.until(r.taskIn("a1", model.TaskDone))
				if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
					t.Errorf("merges (-want +got):\n%s", diff)
				}
				if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
					t.Errorf("detail = %q, want %q", got, MergedDetail+"#42")
				}
			})
		}
	})

	t.Run("SP-18_a_merge_cut_off_by_the_stop_is_recorded_once", func(t *testing.T) {
		cases := []struct {
			name  string
			after forge.PR
			want  []string
		}{
			{"the PR merged goes to post_merge, never RED", mergedPR(), []string{merged42, hooked42}},
			{"the PR still open merges after a re-gate", greenPR(), []string{merged42, merged42, hooked42}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r := newMergeRig(t, mergeConfig())
				m := &blockingMerger{log: r.log, f: r.f, after: c.after, in: make(chan struct{}, 1)}
				r.merger = m
				r.start()
				r.ready("a1", prNumber)
				r.goMerge("a1")
				r.await(m.in)
				r.restart()
				r.until(r.taskIn("a1", model.TaskDone))
				if diff := cmp.Diff(c.want, r.log.all()); diff != "" {
					t.Errorf("merges (-want +got):\n%s", diff)
				}
				if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
					t.Errorf("detail = %q, want %q", got, MergedDetail+"#42")
				}
				states := r.events("a1", model.EventTaskState)
				for _, s := range states {
					if strings.Contains(s, "RED") {
						t.Errorf("task states = %q, want no RED", states)
					}
				}
			})
		}
	})

	t.Run("SP-18_a_hook_cut_off_by_the_stop_keeps_its_hold_and_runs_no_second_time", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.blockHook()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.restart()
		r.until(r.taskIn("a1", model.TaskDone))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Reason != hook.RunningReason(prNumber) {
			t.Fatalf("holds = %+v, want the running hold kept (MG-5)", hs)
		}
		want := MergeErrorDetail + "#42: " + HookCutOffLine + "; merging held for all slots until 'fanin hold lift " +
			hs[0].ID + "'"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("detail = %q, want %q", got, want)
		}
		if !r.hasEvent("a1", model.EventHookFailed)() {
			t.Error("no hook_failed event, want the cut-off hook recorded")
		}
		if n := r.notesOf("a1"); n != 1 {
			t.Errorf("notes = %d, want 1", n)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("SP-18_a_post_merge_task_whose_hook_ended_finishes_without_a_second_hook", func(t *testing.T) {
		failed := (&hook.FailedError{Project: projAlpha, PR: prNumber, HoldID: "h1", LastLine: "boom"}).Error()
		cases := []struct {
			name   string
			end    model.EventType
			detail string
			want   string
		}{
			{"hook finished", model.EventHookFinished, "#42", MergedDetail + "#42"},
			{"hook failed", model.EventHookFailed, failed, MergeErrorDetail + "#42: " + failed},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				r := newMergeRig(t, mergeConfig())
				r.start()
				r.ready("a1", prNumber)
				r.stop()
				r.mergedWhileDown(model.Event{Type: model.EventHookStarted, Detail: "#42"},
					model.Event{Type: c.end, Detail: c.detail})
				r.restartWith(func(*fakeRuntime) {})
				r.until(r.taskIn("a1", model.TaskDone))
				if got := r.lastDetail("a1"); got != c.want {
					t.Errorf("detail = %q, want %q", got, c.want)
				}
				r.quiet()
				if got := r.log.all(); len(got) != 0 {
					t.Errorf("merges and hooks = %v, want none", got)
				}
			})
		}
	})

	t.Run("SP-18_a_post_merge_task_whose_hook_never_started_runs_it_once", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		r.stop()
		r.mergedWhileDown()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges and hooks (-want +got):\n%s", diff)
		}
		if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
			t.Errorf("detail = %q, want %q", got, MergedDetail+"#42")
		}
	})

	t.Run("SP-18_a_cut_off_hook_whose_hold_was_lifted_while_down_ends_merged", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.blockHook()
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(r.hr.in)
		r.stop()
		hs := r.holds()
		if len(hs) != 1 {
			t.Fatalf("holds = %+v, want the running hold", hs)
		}
		if err := r.owner().LiftHold(t.Context(), hs[0].ID); err != nil {
			t.Fatal(err)
		}
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lastDetail("a1"); got != MergedDetail+"#42" {
			t.Errorf("detail = %q, want %q", got, MergedDetail+"#42")
		}
		if r.hasEvent("a1", model.EventHookFailed)() {
			t.Error("hook_failed recorded, want none for a lifted hold")
		}
	})

	t.Run("SP-18_a_cut_off_merge_whose_PR_is_unreadable_goes_to_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		m := &blockingMerger{log: r.log, f: r.f, after: greenPR(), in: make(chan struct{}, 1)}
		r.merger = m
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.await(m.in)
		r.stop()
		r.f.mu.Lock()
		r.f.prs, r.f.errs, r.f.reads = nil, []error{errors.New("forge down")}, 0
		r.f.mu.Unlock()
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		want := MergeErrorDetail + "#42: merge state unreadable after a restart: forge down"
		if got := r.lastDetail("a1"); got != want {
			t.Errorf("detail = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{merged42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("SP-18_a_gate_read_cut_off_without_a_timer_reads_again", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.ready("a1", prNumber)
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetLoopState(ctx, store.LoopState{TaskID: "a1", Phase: loopReading})
		})
		r.restartWith(func(*fakeRuntime) {})
		r.until(func() bool { return len(r.events("a1", model.EventGateVerdict)) == 2 })
		r.until(func() bool { return r.loopOf("a1").Phase == "" })
		if got := r.loopOf("a1").AskedHead; got != greenPR().HeadSHA {
			t.Errorf("asked head = %q, want %q: the read again binds the green head (MG-20)", got, greenPR().HeadSHA)
		}
	})

	t.Run("SP-18_a_stored_gate_without_a_phase_or_a_timer_is_read_again", func(t *testing.T) {
		// Every stored combination without a gate timer leaves the resume with a gate turn started (the
		// invariant), but the idle combination: no phase, no gate state, no go waits for the owner's go.
		type combo struct {
			phase        string
			gate, stands bool
		}
		var cases []struct {
			name string
			loop func(store.LoopState) store.LoopState
		}
		for _, c := range []combo{{"", true, false}, {"", true, true}, {"", false, true}, {loopReading, false, false},
			{loopReading, true, false}, {loopReading, true, true}, {loopChecking, false, false},
			{loopChecking, true, false}, {loopChecking, false, true}, {loopChecking, true, true}} {
			cases = append(cases, struct {
				name string
				loop func(store.LoopState) store.LoopState
			}{fmt.Sprintf("phase %q, gate state %t, go %t, no timer", c.phase, c.gate, c.stands),
				func(l store.LoopState) store.LoopState {
					l.Phase, l.GoStands = c.phase, c.stands
					if !c.gate {
						l.Gate = nil
					}
					return l
				}})
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				cfg := mergeConfig()
				cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
				r := prRig(t, cfg, pendingPR())
				r.start()
				run := r.startPR("a1", "")
				r.report(run, donePR)
				r.until(func() bool { return r.loopOf("a1").Gate != nil })
				r.stop()
				l := c.loop(r.loopOf("a1"))
				armed, err := r.st.ArmedTimers(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				r.tx(func(ctx context.Context, tx *store.Tx) error {
					for _, tm := range armed {
						if tm.TaskID == "a1" && gateTimer(tm.Kind) {
							if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
								return err
							}
						}
					}
					return tx.SetLoopState(ctx, l)
				})
				r.restartWith(func(*fakeRuntime) {})
				r.until(func() bool { return strings.Contains(r.logs.String(), `msg="sched: gate resumed"`) })
			})
		}
	})

	t.Run("SP-18_a_result_reported_while_fanind_is_down_is_taken_on_the_start", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.stop()
		r.report(run, donePR)
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("SP-18_a_result_whose_head_read_was_cut_off_is_taken_again_on_the_start", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunResult(ctx, run.ID, donePR); err != nil {
				return err
			}
			return tx.SetRunState(ctx, run.ID, model.RunReported, "")
		})
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("SP-18_a_gating_task_whose_loop_state_was_not_written_reads_its_gate_again", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunResult(ctx, run.ID, donePR); err != nil {
				return err
			}
			if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "a1", model.TaskGating, "#42"); err != nil {
				return err
			}
			return tx.SetTaskPR(ctx, "a1", prNumber)
		})
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// mergedWhileDown records the merge of a1's PR and then evs, as a stop inside the hook leaves them.
func (r *mergeRig) mergedWhileDown(evs ...model.Event) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: "a1",
			RunID: RunID("a1", 1), Detail: MergedDetail + "#42"}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a1", model.TaskPostMerge, MergedDetail+"#42"); err != nil {
			return err
		}
		for _, ev := range evs {
			ev.Project, ev.TaskID = projAlpha, "a1"
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
}
