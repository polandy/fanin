package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	migSeries = `migrations/(\d{4})_`
	mig0104   = "store/migrations/0104_base.sql"
	mig0105   = "store/migrations/0105_a1.sql"
	mig0106   = "store/migrations/0106_a2.sql"
)

// reserveRig runs a1, a2 and a3 in a reserve_numbers project whose base ends at 0104; they hold 0105, 0106 and 0107.
func reserveRig(t *testing.T) (*mergeRig, *fakeClashes, []model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].ReserveNumbers = true
	fc := newFakeClashes(mig0104)
	r := prRig(t, cfg)
	r.clashes = fc
	r.withOwner()
	r.start()
	ids := []model.TaskID{"a1", "a2", "a3"}
	runs := make([]model.Run, len(ids))
	for i, id := range ids {
		runs[i] = r.startPR(id, "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ReserveNumber(ctx, projAlpha, migSeries, id, 104)
			return err
		})
	}
	return r, fc, runs
}

// startedWith waits for the run id to start and returns its prompt.
func (r *mergeRig) startedWith(id model.RunID) string {
	r.t.Helper()
	var prompt string
	r.until(func() bool {
		i := slices.IndexFunc(r.rt.starts(), func(sp runtime.RunSpec) bool { return sp.RunID == id })
		if i >= 0 {
			prompt = r.rt.starts()[i].Prompt
		}
		return i >= 0
	})
	return prompt
}

// noQuestions fails when any of ids was ever asked a question.
func (r *mergeRig) noQuestions(ids ...model.TaskID) {
	r.t.Helper()
	for _, id := range ids {
		if got := r.events(id, model.EventQuestionAsked); len(got) != 0 {
			r.t.Errorf("questions asked for %s = %q, want none", id, got)
		}
		if qs, err := r.st.OpenTaskQuestions(r.t.Context(), id); err != nil || len(qs) != 0 {
			r.t.Errorf("open questions of %s = %v (err %v), want none", id, qs, err)
		}
	}
}

// reservedOf is the numbers id holds in the migrations series.
func (r *mergeRig) reservedOf(id model.TaskID) []int {
	r.t.Helper()
	got, err := r.st.Reservations(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return got[migSeries]
}

func TestReserveWaitParks(t *testing.T) {
	parallel(t)
	t.Run("CH-71_a_blocked_report_above_lower_open_holders_parks_after_them_without_a_question", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[2], verifyRed("12"))
		r.until(r.taskIn("a3", model.TaskQueued))
		r.report(runs[1], model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: "0106 needs 0105 on main"})
		r.until(r.taskIn("a2", model.TaskQueued))
		if diff := cmp.Diff([]model.TaskID{"a1", "a2"}, r.task("a3").After); diff != "" {
			t.Errorf("after of a3 (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]model.TaskID{"a1"}, r.task("a2").After); diff != "" {
			t.Errorf("after of a2 (-want +got):\n%s", diff)
		}
		got := r.events("a3", model.EventTaskResumed)
		if len(got) != 1 || !strings.HasPrefix(got[0], ReserveWaitDetail) ||
			!strings.Contains(got[0], "0105 of task a1") || !strings.Contains(got[0], "0106 of task a2") {
			t.Errorf("task_resumed of a3 = %q, want one reserve wait naming a1 and a2", got)
		}
		if n := len(r.fixTasks()); n != 0 {
			t.Errorf("suspect fix tasks = %d, want none: the red is a wait", n)
		}
		r.noQuestions("a1", "a2", "a3")
	})
	t.Run("CH-71_the_lowest_holder_is_not_parked", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[0], model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "0105 is the lowest"})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.events("a1", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed of a1 = %q, want none", got)
		}
	})
	t.Run("CH-72_a_red_CI_gate_above_lower_open_holders_parks_without_a_fix_nudge", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		red := redPR()
		red.Number = prThird
		r.f.answerFor(red)
		r.report(runs[2], model.Result{Kind: model.ResultDonePR, PR: prThird})
		r.until(r.taskIn("a3", model.TaskQueued))
		if diff := cmp.Diff([]model.TaskID{"a1", "a2"}, r.task("a3").After); diff != "" {
			t.Errorf("after of a3 (-want +got):\n%s", diff)
		}
		if got := r.rt.sent(runs[2].Worker.Agent); len(got) != 0 {
			t.Errorf("a3 got %q, want no fix nudge while it waits", got)
		}
		r.noQuestions("a3")
	})
}

func TestReserveWaitResumesInSeriesOrder(t *testing.T) {
	parallel(t)
	t.Run("CH-73_merges_0105_then_0106_resume_each_holder_in_turn_and_no_question_is_asked", func(t *testing.T) {
		r, fc, runs := reserveRig(t)
		r.report(runs[2], verifyRed("12"))
		r.until(r.taskIn("a3", model.TaskQueued))
		r.report(runs[1], verifyRed("12"))
		r.until(r.taskIn("a2", model.TaskQueued))

		fc.addBase(mig0105)
		r.report(runs[0], model.Result{Kind: model.ResultDonePR, PR: prNumber})
		r.until(r.taskIn("a1", model.TaskDone))
		got := r.startedWith(RunID("a2", 2))
		if !strings.Contains(got, ReserveWaitDetail) || !strings.Contains(got, "merge origin/main") {
			t.Errorf("a2's next prompt = %q, want the reserve wait and the merge of main", got)
		}
		r.quiet()
		if st := r.task("a3").State; st != model.TaskQueued {
			t.Errorf("a3 = %s after 0105 merged, want queued behind a2", st)
		}
		if diff := cmp.Diff([]int{106}, r.reservedOf("a2")); diff != "" {
			t.Errorf("a2 holds (-want +got):\n%s", diff)
		}

		fc.addBase(mig0106)
		second := greenPR()
		second.Number = prSecond
		r.f.answerFor(second)
		r.report(r.run(RunID("a2", 2)), model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(r.taskIn("a2", model.TaskDone))
		r.startedWith(RunID("a3", 2))
		if diff := cmp.Diff([]int{107}, r.reservedOf("a3")); diff != "" {
			t.Errorf("a3 holds (-want +got):\n%s", diff)
		}
		r.noQuestions("a1", "a2", "a3")
	})
}

func TestReserveWaitCanceledHolder(t *testing.T) {
	parallel(t)
	t.Run("CH-74_a_canceled_0105_holder_releases_its_number_and_the_holders_above_renumber_down", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[2], verifyRed("12"))
		r.until(r.taskIn("a3", model.TaskQueued))
		r.report(runs[1], verifyRed("12"))
		r.until(r.taskIn("a2", model.TaskQueued))
		if err := r.owner().Cancel(r.t.Context(), "a1", "", "dropped"); err != nil {
			t.Fatal(err)
		}
		r.until(func() bool { return slices.Equal(r.reservedOf("a3"), []int{106}) })
		if diff := cmp.Diff([]int{105}, r.reservedOf("a2")); diff != "" {
			t.Errorf("a2 holds (-want +got):\n%s", diff)
		}
		got := r.startedWith(RunID("a2", 2))
		if !strings.Contains(got, "rename your file to 0105") {
			t.Errorf("a2's next prompt = %q, want the renumber note to 0105", got)
		}
		notes := r.events("a3", model.EventClashDetected)
		if len(notes) != 1 || !strings.Contains(notes[0], "0107") || !strings.Contains(notes[0], "0106") {
			t.Errorf("clash_detected of a3 = %q, want one renumber 0107 to 0106", notes)
		}
		if st := r.task("a3").State; st != model.TaskQueued {
			t.Errorf("a3 = %s, want queued behind a2", st)
		}
		r.noQuestions("a2", "a3")
	})
	t.Run("CH-74_reserveMoves_closes_only_the_gaps_above_the_base", func(t *testing.T) {
		moves := reserveMoves([]store.Reservation{{Number: 105, Task: "a1"}, {Number: 107, Task: "a3"}}, 104)
		want := []reserveMove{{task: "a3", from: 107, to: 106}}
		if diff := cmp.Diff(want, moves, cmp.AllowUnexported(reserveMove{})); diff != "" {
			t.Errorf("moves (-want +got):\n%s", diff)
		}
		if got := reserveMoves([]store.Reservation{{Number: 104, Task: "a1"}, {Number: 105, Task: "a2"}}, 104); len(got) != 0 {
			t.Errorf("moves of a contiguous series = %v, want none", got)
		}
	})
}

func TestReserveWaitEdges(t *testing.T) {
	parallel(t)
	t.Run("CH-71_a_needs_secret_block_is_never_parked", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[2], model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsSecret, Text: "token"})
		r.until(r.taskIn("a3", model.TaskNeedsOwner))
		if got := r.events("a3", model.EventTaskResumed); len(got) != 0 {
			t.Errorf("task_resumed of a3 = %q, want none", got)
		}
	})
	t.Run("CH-76_a_parked_waiter_takes_no_active_PR_place", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[2], verifyRed("12"))
		r.until(r.taskIn("a3", model.TaskQueued))
		var open []model.OpenPR
		r.onLoop(func(ctx context.Context) {
			var err error
			if open, err = r.s.openPRs(ctx, r.alpha()); err != nil {
				t.Error(err)
			}
		})
		i := slices.IndexFunc(open, func(o model.OpenPR) bool { return o.Task == "a3" })
		if i < 0 || open[i].Class != model.ClassParked || open[i].Unpark != model.UnparkReserve ||
			!strings.Contains(open[i].Reason, "a1, a2") {
			t.Errorf("open PRs = %+v, want a3 parked on its reserve wait behind a1, a2", open)
		}
	})
	t.Run("CH-74_an_unreadable_base_moves_nothing_and_lets_dispatch_go_on", func(t *testing.T) {
		r, fc, runs := reserveRig(t)
		r.report(runs[1], verifyRed("12"))
		r.until(r.taskIn("a2", model.TaskQueued))
		fc.mu.Lock()
		fc.baseFail = errors.New("fetch refused")
		fc.mu.Unlock()
		if err := r.owner().Cancel(r.t.Context(), "a1", "", "dropped"); err != nil {
			t.Fatal(err)
		}
		r.startedWith(RunID("a2", 2))
		if diff := cmp.Diff([]int{106}, r.reservedOf("a2")); diff != "" {
			t.Errorf("a2 holds (-want +got):\n%s", diff)
		}
		if !strings.Contains(r.logs.String(), "reserve gap scan failed") {
			t.Errorf("log lacks the failed gap scan:\n%s", r.logs.String())
		}
	})
	t.Run("CH-74_holders_that_changed_since_the_read_are_stale_and_move_nothing", func(t *testing.T) {
		r, _, _ := reserveRig(t)
		var err error
		r.onLoop(func(ctx context.Context) {
			err = r.s.gapClose(ctx, r.alpha(), gapPlan{series: migSeries, width: 4,
				holders: []store.Reservation{{Number: 106, Task: "a2"}}, moves: []reserveMove{{task: "a2", from: 106, to: 105}}})
		})
		if !errors.Is(err, errGapStale) {
			t.Errorf("gapClose over changed holders = %v, want errGapStale", err)
		}
		if diff := cmp.Diff([]int{106}, r.reservedOf("a2")); diff != "" {
			t.Errorf("a2 holds (-want +got):\n%s", diff)
		}
	})
	t.Run("CH-74_dispatch_waits_while_a_scan_is_in_flight", func(t *testing.T) {
		r, _, _ := reserveRig(t)
		r.quiet()
		r.onLoop(func(ctx context.Context) {
			for _, inFlight := range []int{1, 0} {
				r.s.gaps.scans[projAlpha] = inFlight
				if held, err := r.s.gapHeld(ctx, r.alpha()); err != nil || held != (inFlight > 0) {
					t.Errorf("gapHeld with %d scans in flight = %t, %v; want %t", inFlight, held, err, inFlight > 0)
				}
			}
		})
	})
	t.Run("CH-74_gapReleased", func(t *testing.T) {
		a := store.Reservation{Number: 105, Task: "a1"}
		b := store.Reservation{Number: 106, Task: "a2"}
		for _, tc := range []struct {
			name      string
			last, cur []store.Reservation
			seen      bool
			want      bool
		}{
			{"first_look_with_holders_scans", nil, []store.Reservation{a}, false, true},
			{"first_look_without_holders_does_not", nil, nil, false, false},
			{"a_new_holder_is_no_release", []store.Reservation{a}, []store.Reservation{a, b}, true, false},
			{"a_gone_holder_is_a_release", []store.Reservation{a, b}, []store.Reservation{b}, true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := gapReleased(map[string][]store.Reservation{migSeries: tc.last},
					map[string][]store.Reservation{migSeries: tc.cur}, tc.seen)
				if got != tc.want {
					t.Errorf("gapReleased = %v, want %v", got, tc.want)
				}
			})
		}
	})
}

func TestReserveWaitContinuationRechecks(t *testing.T) {
	parallel(t)
	t.Run("CH-74_a_release_after_fill's_check_still_holds_the_continuation_until_the_scan", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[1], verifyRed("12"))
		r.until(r.taskIn("a2", model.TaskQueued))
		var cont continued
		var err error
		var scans int
		var again bool
		r.onLoop(func(ctx context.Context) {
			p := r.alpha()
			if _, err = r.s.gapHeld(ctx, p); err != nil {
				return
			}
			if err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "dropped")
			}); err != nil {
				return
			}
			if cont, err = r.s.continuation(ctx, p, r.task("a2")); err != nil {
				return
			}
			scans = r.s.gaps.scans[p.Name]
			again, err = r.s.gapHeld(ctx, p)
		})
		if err != nil {
			t.Fatal(err)
		}
		if !cont.held || cont.ok || scans != 1 {
			t.Errorf("continuation = held %v ok %v with %d scans, want held behind one gap scan", cont.held, cont.ok, scans)
		}
		if !again {
			t.Errorf("gapHeld while the scan is in flight = false, want held")
		}
		r.until(func() bool { return slices.Equal(r.reservedOf("a2"), []int{105}) })
	})
	t.Run("CH-74_a_scan_in_flight_holds_dispatch_without_a_second_scan", func(t *testing.T) {
		r, _, runs := reserveRig(t)
		r.report(runs[1], verifyRed("12"))
		r.until(r.taskIn("a2", model.TaskQueued))
		var first, second bool
		var err error
		var scans int
		r.onLoop(func(ctx context.Context) {
			p := r.alpha()
			if first, err = r.s.gapHeld(ctx, p); err != nil {
				return
			}
			if err = r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "dropped")
			}); err != nil {
				return
			}
			if _, err = r.s.gapHeld(ctx, p); err != nil {
				return
			}
			second, err = r.s.gapHeld(ctx, p)
			scans = r.s.gaps.scans[p.Name]
		})
		if err != nil {
			t.Fatal(err)
		}
		if !second || scans != 1 {
			t.Errorf("gapHeld in flight = %v with %d scans (first %v), want held behind one scan", second, scans, first)
		}
	})
}
