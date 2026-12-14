package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func setHold(t *testing.T, s *Store, h model.Hold) string {
	t.Helper()
	var id string
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		id, err = tx.SetHold(ctx, h)
		return err
	})
	return id
}

func liftHold(t *testing.T, s *Store, id string) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.LiftHold(ctx, id) })
}

type holdCheck struct {
	merge, dispatch string // ID of the blocking hold, "" when free
	pr              int    // the PR of the task whose merge is asked about
}

func checkHolds(t *testing.T, s *Store, task model.TaskID, want holdCheck) {
	t.Helper()
	ctx := context.Background()
	for _, c := range []struct {
		what string
		fn   func(context.Context, string, model.TaskID) (model.Hold, bool, error)
		want string
	}{{"MergeHold", func(ctx context.Context, p string, t model.TaskID) (model.Hold, bool, error) {
		return s.MergeHold(ctx, p, t, want.pr)
	}, want.merge}, {"DispatchHold", s.DispatchHold, want.dispatch}} {
		h, ok, err := c.fn(ctx, project, task)
		if err != nil {
			t.Fatalf("%s(%s): %v", c.what, task, err)
		}
		if ok != (c.want != "") || h.ID != c.want {
			t.Errorf("%s(%s) = %q %v, want %q", c.what, task, h.ID, ok, c.want)
		}
	}
}

// hookFailed is the reason a failed post-merge hook leaves.
const hookFailed = "failed: deploy exited 1"

// fixTask is the fix task of the ci holds below.
const fixTask = "fix"

func TestHolds(t *testing.T) {
	t.Run("MG-4_merge_hold_stops_every_merge_until_lifted", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldMerge, Reason: hookFailed})
		for _, task := range []model.TaskID{"t1", "t2"} {
			checkHolds(t, s, task, holdCheck{merge: id})
		}
		other, ok, err := s.MergeHold(context.Background(), projectB, "t1", 0)
		if err != nil || ok {
			t.Errorf("MergeHold of another project = %q %v %v, want none", other.ID, ok, err)
		}
		liftHold(t, s, id)
		checkHolds(t, s, "t1", holdCheck{})
		want := []model.EventType{model.EventHoldSet, model.EventHoldLifted}
		if d := cmp.Diff(want, eventTypes(t, s, "")); d != "" {
			t.Errorf("project events (-want +got):\n%s", d)
		}
	})

	t.Run("MG-9_stop_hold_stops_every_merge_and_every_fresh_worker_until_lifted", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldStop, Reason: hookFailed})
		for _, task := range []model.TaskID{"t1", "t2"} {
			checkHolds(t, s, task, holdCheck{merge: id, dispatch: id})
		}
		liftHold(t, s, id)
		checkHolds(t, s, "t1", holdCheck{})
	})

	t.Run("MG-8_ci_hold_stops_workers_and_merges_but_its_fix_task", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, Reason: "main red", FixTask: fixTask})
		checkHolds(t, s, "t1", holdCheck{merge: id, dispatch: id})
		checkHolds(t, s, fixTask, holdCheck{})
		if d := cmp.Diff([]model.EventType{model.EventHoldSet}, eventTypes(t, s, fixTask)); d != "" {
			t.Errorf("fix task events (-want +got):\n%s", d)
		}
	})

	t.Run("MG-31_release_hold_stops_every_merge_but_its_own_PR_and_no_worker", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldRelease, Reason: "v1.2.0", PR: 7})
		checkHolds(t, s, "t1", holdCheck{merge: id, pr: 42})
		checkHolds(t, s, "t1", holdCheck{merge: id})
		checkHolds(t, s, "rel", holdCheck{pr: 7})
		holds, err := s.Holds(context.Background(), project)
		if err != nil || len(holds) != 1 || holds[0].PR != 7 {
			t.Errorf("Holds = %+v %v, want the release hold on PR 7", holds, err)
		}
		liftHold(t, s, id)
		checkHolds(t, s, "t1", holdCheck{pr: 42})
	})

	t.Run("MG-4 MG-8 holds are lifted one by one", func(t *testing.T) {
		s, _ := newStore(t)
		ci := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask})
		merge := setHold(t, s, model.Hold{ID: "merge-1", Project: project, Kind: model.HoldMerge})
		checkHolds(t, s, fixTask, holdCheck{merge: merge})
		checkHolds(t, s, "t1", holdCheck{merge: ci, dispatch: ci})
		liftHold(t, s, ci)
		checkHolds(t, s, "t1", holdCheck{merge: merge})
		liftHold(t, s, merge)
		checkHolds(t, s, "t1", holdCheck{})
		holds, err := s.Holds(context.Background(), project)
		if err != nil || len(holds) != 0 {
			t.Errorf("Holds = %v %v, want none active", holds, err)
		}
	})
}

func TestLiftHoldBecause(t *testing.T) {
	t.Run("MG-8_a_green_lift_names_its_cause", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			holds, err := tx.Holds(ctx, project)
			if err != nil || len(holds) != 1 || holds[0].ID != id {
				t.Errorf("Tx.Holds = %+v %v, want the ci hold", holds, err)
			}
			return tx.LiftHoldBecause(ctx, id, "main green at bbb222")
		})
		evs, err := s.Events(context.Background(), fixTask)
		if err != nil {
			t.Fatal(err)
		}
		last := evs[len(evs)-1]
		if want := "ci hold " + id + " lifted: main green at bbb222"; last.Type != model.EventHoldLifted ||
			last.Detail != want {
			t.Errorf("last event = %s %q, want hold_lifted %q", last.Type, last.Detail, want)
		}
	})
	t.Run("MG-8_a_lifted_hold_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask})
		liftHold(t, s, id)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.LiftHoldBecause(ctx, id, "main green")
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("LiftHoldBecause = %v, want ErrNotFound", err)
		}
	})
}

func TestSetHoldReason(t *testing.T) {
	t.Run("MG-4_failed_hook_rewrites_the_reason_of_its_hold", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldMerge, Reason: "hook running"})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetHoldReason(ctx, id, hookFailed)
		})
		holds, err := s.Holds(context.Background(), project)
		if err != nil || len(holds) != 1 || holds[0].Reason != hookFailed {
			t.Errorf("Holds = %+v %v, want the new reason", holds, err)
		}
	})
	t.Run("MG-4_a_lifted_or_unknown_hold_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldMerge})
		liftHold(t, s, id)
		for _, h := range []string{id, "nope"} {
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				return tx.SetHoldReason(ctx, h, "deploy exited 1")
			})
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("SetHoldReason(%s) = %v, want ErrNotFound", h, err)
			}
		}
	})
}

// see SCENARIOS VF-48
func TestHoldReasonKeepsALongCause(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		want   int
	}{
		{"VF-48_a_reason_past_the_field_cap_is_kept_whole", strings.Repeat("r", model.FieldCap+600), model.FieldCap + 600},
		{"VF-48_a_reason_past_the_hold_cap_is_cut_to_it", strings.Repeat("r", model.HoldReasonCap+10), model.HoldReasonCap},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, _ := newStore(t)
			setHold(t, s, model.Hold{Project: project, Kind: model.HoldStop, Reason: c.reason})
			holds, err := s.Holds(context.Background(), project)
			if err != nil || len(holds) != 1 {
				t.Fatalf("Holds = %+v %v, want one", holds, err)
			}
			if got := len(holds[0].Reason); got != c.want {
				t.Errorf("reason has %d characters, want %d", got, c.want)
			}
		})
	}
}

func TestHoldFailures(t *testing.T) {
	s, _ := newStore(t)
	id := setHold(t, s, model.Hold{ID: "h1", Project: project, Kind: model.HoldMerge})
	liftHold(t, s, id)
	tests := []struct {
		name string
		fn   func(ctx context.Context, tx *Tx) error
		want error
	}{
		{"unknown kind", func(ctx context.Context, tx *Tx) error {
			return second(tx.SetHold(ctx, model.Hold{Project: project, Kind: unknownValue}))
		}, model.ErrUnknownValue},
		{"no project", func(ctx context.Context, tx *Tx) error {
			return second(tx.SetHold(ctx, model.Hold{Kind: model.HoldMerge}))
		}, ErrInvalid},
		{"ci without fix task", func(ctx context.Context, tx *Tx) error {
			return second(tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI}))
		}, ErrInvalid},
		{"release without PR", func(ctx context.Context, tx *Tx) error {
			return second(tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldRelease}))
		}, ErrInvalid},
		{caseDup, func(ctx context.Context, tx *Tx) error {
			return second(tx.SetHold(ctx, model.Hold{ID: "h1", Project: project, Kind: model.HoldMerge}))
		}, nil},
		{"lift twice", func(ctx context.Context, tx *Tx) error { return tx.LiftHold(ctx, "h1") }, ErrNotFound},
		{"lift unknown", func(ctx context.Context, tx *Tx) error { return tx.LiftHold(ctx, "nope") }, ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.Transition(context.Background(), tt.fn)
			if err == nil {
				t.Fatal("Transition succeeded, want an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("Transition: %v, want %v", err, tt.want)
			}
		})
	}
	if _, err := s.db.ExecContext(context.Background(), `UPDATE holds SET kind = 'nap', lifted_at = 0`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.DispatchHold(context.Background(), project, "t1"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("DispatchHold on a corrupt row: %v, want ErrCorrupt", err)
	}
}

func TestLastCIBase(t *testing.T) {
	t.Run("MG-8_the_newest_ci_hold_with_a_base_head_counts_even_when_lifted", func(t *testing.T) {
		st, _ := newStore(t)
		ctx := context.Background()
		if got, err := st.LastCIBase(ctx, cursorAlpha); err != nil || got != "" {
			t.Fatalf("LastCIBase with no hold = %q %v, want empty", got, err)
		}
		id := setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldCI, FixTask: "t1", BaseSHA: shaABC})
		setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldCI, FixTask: "t2"})
		liftHold(t, st, id)
		if got, err := st.LastCIBase(ctx, cursorAlpha); err != nil || got != shaABC {
			t.Errorf("LastCIBase = %q %v, want abc", got, err)
		}
		if got, err := st.LastCIBase(ctx, "beta"); err != nil || got != "" {
			t.Errorf("LastCIBase of another project = %q %v, want empty", got, err)
		}
	})
}

func TestSetHoldFix(t *testing.T) {
	t.Run("MG-8_re-points_an_active_ci_hold_and_appends_hold_set", func(t *testing.T) {
		st, _ := newStore(t)
		id := setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldCI, FixTask: "t1"})
		mustTx(t, st, func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, id, "t2") })
		hs, err := st.Holds(t.Context(), cursorAlpha)
		if err != nil || len(hs) != 1 || hs[0].FixTask != "t2" {
			t.Fatalf("holds = %+v %v, want the fix task t2", hs, err)
		}
		var all []model.Hold
		mustTx(t, st, func(ctx context.Context, tx *Tx) error {
			var err error
			all, err = tx.AllHolds(ctx)
			return err
		})
		if len(all) != 1 || all[0].ID != id {
			t.Errorf("Tx.AllHolds = %+v, want the one hold", all)
		}
	})
	t.Run("MG-8_refuses_a_lifted_hold_and_a_hold_of_another_kind", func(t *testing.T) {
		st, _ := newStore(t)
		ci := setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldCI, FixTask: "t1"})
		stop := setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldStop})
		liftHold(t, st, ci)
		err := st.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, ci, "t2") })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("SetHoldFix on a lifted hold = %v, want ErrNotFound", err)
		}
		err = st.Transition(t.Context(), func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, stop, "t2") })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SetHoldFix on a stop hold = %v, want ErrInvalid", err)
		}
	})
}

func TestCIHoldMarksFixLane(t *testing.T) {
	lane := func(t *testing.T, st *Store, id model.TaskID) bool {
		t.Helper()
		got, err := st.Task(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return got.FixLane
	}
	t.Run("MG-8_a_ci_hold_marks_its_fix_task_as_fix_lane_for_good", func(t *testing.T) {
		st, _ := newStore(t)
		createTasks(t, st, "t1")
		id := setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldCI, FixTask: "t1"})
		liftHold(t, st, id)
		if !lane(t, st, "t1") {
			t.Errorf("t1 FixLane = false after the hold was set and lifted, want true")
		}
	})
	t.Run("MG-8_re-pointing_a_ci_hold_marks_the_new_fix_task", func(t *testing.T) {
		st, _ := newStore(t)
		createTasks(t, st, "t1", "t2")
		id := setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldCI, FixTask: "t1"})
		mustTx(t, st, func(ctx context.Context, tx *Tx) error { return tx.SetHoldFix(ctx, id, "t2") })
		if !lane(t, st, "t2") {
			t.Errorf("t2 FixLane = false, want true")
		}
	})
	t.Run("MG-8_a_stop_hold_marks_no_task", func(t *testing.T) {
		st, _ := newStore(t)
		createTasks(t, st, "t1")
		setHold(t, st, model.Hold{Project: cursorAlpha, Kind: model.HoldStop})
		if lane(t, st, "t1") {
			t.Errorf("t1 FixLane = true after a stop hold, want false")
		}
	})
}

// shaABC is the commit SHA the hold and loop tests share.
const shaABC = "abc"

// TestHoldEventAttrs: hold_set and hold_lifted carry the kind, id and reason as attrs (SCENARIOS EA-8).
func TestHoldEventAttrs(t *testing.T) {
	t.Run("EA-8_set_and_lift_events_carry_kind_id_and_reason", func(t *testing.T) {
		s, _ := newStore(t)
		var id string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			id, err = tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldMerge, Reason: "post-merge red"})
			return err
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.LiftHoldBecause(ctx, id, "fixed") })
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil || len(evs) != 2 {
			t.Fatalf("EventsAfter = %v, %v; want two events", evs, err)
		}
		want := []model.Attrs{
			{model.AttrHoldKind: string(model.HoldMerge), model.AttrHoldID: id, model.AttrReason: "post-merge red"},
			{model.AttrHoldKind: string(model.HoldMerge), model.AttrHoldID: id, model.AttrReason: "fixed"},
		}
		got := []model.Attrs{evs[0].Attrs, evs[1].Attrs}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("hold attrs (-want +got):\n%s", diff)
		}
	})
	t.Run("EA-8_a_lift_without_a_reason_has_no_reason_attr", func(t *testing.T) {
		s, _ := newStore(t)
		var id string
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			id, err = tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldStop})
			return err
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.LiftHold(ctx, id) })
		evs, err := s.EventsAfter(context.Background(), 0, 10)
		if err != nil || len(evs) != 2 {
			t.Fatalf("EventsAfter = %v, %v; want two events", evs, err)
		}
		want := model.Attrs{model.AttrHoldKind: string(model.HoldStop), model.AttrHoldID: id}
		if diff := cmp.Diff(want, evs[1].Attrs); diff != "" {
			t.Errorf("hold_lifted attrs (-want +got):\n%s", diff)
		}
	})
	t.Run("EA-11_a_hold_attr_with_an_unknown_kind_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHoldSet, Project: project,
				Attrs: model.Attrs{model.AttrHoldKind: "bogus", model.AttrHoldID: "h"}})
			return err
		})
		if !errors.Is(err, model.ErrInvalidAttrs) || !errors.Is(err, ErrInvalid) {
			t.Errorf("AppendEvent err = %v, want ErrInvalid wrapping model.ErrInvalidAttrs", err)
		}
	})
}

func TestDispatchHoldThrough(t *testing.T) {
	t.Run("MG-8_ci_through_skips_every_ci_hold_but_never_a_stop_hold", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask})
		if h, ok, err := s.DispatchHoldThrough(ctx, project, "t1", false); err != nil || !ok || h.Kind != model.HoldCI {
			t.Errorf("DispatchHoldThrough(false) = %+v %v %v, want the ci hold", h, ok, err)
		}
		if h, ok, err := s.DispatchHoldThrough(ctx, project, "t1", true); err != nil || ok {
			t.Errorf("DispatchHoldThrough(true) = %+v %v %v, want no hold", h, ok, err)
		}
		stop := setHold(t, s, model.Hold{Project: project, Kind: model.HoldStop, Reason: hookFailed})
		if h, ok, err := s.DispatchHoldThrough(ctx, project, "t1", true); err != nil || !ok || h.ID != stop {
			t.Errorf("DispatchHoldThrough(true) = %+v %v %v, want the stop hold %s", h, ok, err, stop)
		}
	})
}

func TestLastTaskEvent(t *testing.T) {
	t.Run("MG-8_reads_the_newest_event_of_a_type_and_none_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		createTasks(t, s, "t1")
		if _, err := s.LastTaskEvent(ctx, "t1", model.EventTaskExpedited); !errors.Is(err, ErrNotFound) {
			t.Errorf("LastTaskEvent with none = %v, want ErrNotFound", err)
		}
		for _, d := range []string{"older", "newer"} {
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskExpedited, Project: project, TaskID: "t1",
					Detail: d})
				return err
			})
		}
		if ev, err := s.LastTaskEvent(ctx, "t1", model.EventTaskExpedited); err != nil || ev.Detail != "newer" {
			t.Errorf("LastTaskEvent = %+v %v, want the newer", ev, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LastTaskEvent(ctx, "t1", model.EventTaskExpedited); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("LastTaskEvent on a closed store = %v, want a read error", err)
		}
	})
}

func TestHoldScope(t *testing.T) {
	ctx := context.Background()
	t.Run("FX-2_a_hold_without_a_scope_is_a_base_hold", func(t *testing.T) {
		s, _ := newStore(t)
		setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask})
		holds, err := s.Holds(ctx, project)
		if err != nil || len(holds) != 1 || holds[0].Scope != model.HoldScopeBase || len(holds[0].PRs) != 0 {
			t.Errorf("holds = %+v %v, want one base hold without PRs", holds, err)
		}
	})
	t.Run("FX-2_a_branches_hold_keeps_its_scope_and_PR_list", func(t *testing.T) {
		s, _ := newStore(t)
		setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask,
			Scope: model.HoldScopeBranches, PRs: []int{12, 15}})
		holds, err := s.Holds(ctx, project)
		if err != nil || len(holds) != 1 {
			t.Fatalf("holds = %+v %v, want one hold", holds, err)
		}
		if diff := cmp.Diff([]int{12, 15}, holds[0].PRs); diff != "" || holds[0].Scope != model.HoldScopeBranches {
			t.Errorf("hold = %+v (PRs -want +got):\n%s", holds[0], diff)
		}
	})
	t.Run("FX-2_an_unknown_scope_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask, Scope: "everything"})
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SetHold(scope everything) = %v, want ErrInvalid", err)
		}
	})
	t.Run("FX-2_a_PR_number_below_1_is_invalid", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask,
				Scope: model.HoldScopeBranches, PRs: []int{0}})
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SetHold(PR 0) = %v, want ErrInvalid", err)
		}
	})
}

func TestSharedRedHold(t *testing.T) {
	ctx := context.Background()
	shared := model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask, Scope: model.HoldScopeBranches,
		PRs: []int{12}, Reason: model.SharedRedPrefix + "build"}
	t.Run("FX-3_the_PR_list_of_a_shared_red_hold_grows", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, shared)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetHoldPRs(ctx, id, []int{12, 15}) })
		holds, err := s.Holds(ctx, project)
		if err != nil || len(holds) != 1 {
			t.Fatalf("holds = %+v %v, want one", holds, err)
		}
		if diff := cmp.Diff([]int{12, 15}, holds[0].PRs); diff != "" {
			t.Errorf("PRs (-want +got):\n%s", diff)
		}
	})
	t.Run("FX-3_a_PR_number_below_1_or_a_lifted_hold_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, shared)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetHoldPRs(ctx, id, []int{0}) })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("SetHoldPRs(0) = %v, want ErrInvalid", err)
		}
		liftHold(t, s, id)
		err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetHoldPRs(ctx, id, []int{3}) })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("SetHoldPRs on a lifted hold = %v, want ErrNotFound", err)
		}
	})
	t.Run("FX-3_the_lift_of_a_shared_red_hold_appends_shared_red_lifted", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, shared)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.LiftHoldBecause(ctx, id, "fix PR merged #9") })
		evs, err := s.Events(ctx, fixTask)
		if err != nil {
			t.Fatal(err)
		}
		last := evs[len(evs)-1]
		if last.Type != model.EventSharedRedLifted || last.Attrs[model.AttrHoldID] != id ||
			last.Attrs[model.AttrReason] != "fix PR merged #9" {
			t.Errorf("last event = %+v, want shared_red_lifted of %s", last, id)
		}
	})
	t.Run("FX-3_the_lift_of_another_ci_hold_appends_no_shared_red_lifted", func(t *testing.T) {
		s, _ := newStore(t)
		id := setHold(t, s, model.Hold{Project: project, Kind: model.HoldCI, FixTask: fixTask, Reason: "main is red"})
		liftHold(t, s, id)
		evs, err := s.Events(ctx, fixTask)
		if err != nil {
			t.Fatal(err)
		}
		if last := evs[len(evs)-1]; last.Type != model.EventHoldLifted {
			t.Errorf("last event = %s, want hold_lifted", last.Type)
		}
	})
}
