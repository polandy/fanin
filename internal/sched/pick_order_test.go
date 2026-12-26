package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// boundaryHost runs commit once, right after the at-th answer the admission gets from its host: between two reads of
// a pick, on the loop goroutine, so the place of the commit is exact.
type boundaryHost struct {
	admissionHost
	at     int
	commit func()
}

func (b *boundaryHost) answered() {
	if b.at--; b.at == 0 {
		b.commit()
	}
}

func (b *boundaryHost) view(ctx context.Context, p config.Project) (projectView, error) {
	defer b.answered()
	return b.admissionHost.view(ctx, p)
}

func (b *boundaryHost) quotaSkips(id model.TaskID) bool {
	defer b.answered()
	return b.admissionHost.quotaSkips(id)
}

func (b *boundaryHost) branchWait(ctx context.Context, p config.Project, t model.Task) (bool, error) {
	defer b.answered()
	return b.admissionHost.branchWait(ctx, p, t)
}

// moveThenFree is a queue with t3 before t4 where nothing may start until free runs.
type moveThenFree struct {
	name  string
	setup func(t *testing.T) *harness
	free  func(ctx context.Context, h *harness) error
}

func cancelF1(ctx context.Context, h *harness) error {
	return owner.New(h.st, owner.NoDeliverer{}, nil).Cancel(ctx, "f1", "", cancelReason)
}

// see SCENARIOS CH-90, OA-55
func TestMoveBeforeAFreeDecidesTheStart(t *testing.T) {
	parallel(t)
	const holdID = "h-order"
	cases := []moveThenFree{
		{"CH-90_a_full_lane", func(t *testing.T) *harness {
			h := newHarness(t, laneConfig())
			for _, id := range []model.TaskID{"f1", "f2", "t3", "t4"} {
				h.laneTask(id)
			}
			h.start()
			h.until(h.runIn(RunID("f1", 1), model.RunWorking))
			h.until(h.runIn(RunID("f2", 1), model.RunWorking))
			return h
		}, cancelF1},
		{"CH-90_the_one_lane_task_of_a_paused_project", func(t *testing.T) *harness {
			h := newHarness(t, laneConfig())
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.RequestPause(ctx, projAlpha)
				return err
			})
			h.addTask(ownerTask("a1")) // its start consumes the request, so the project is paused
			for _, id := range []model.TaskID{"f1", "t3", "t4"} {
				h.laneTask(id)
			}
			h.start()
			h.until(h.runIn(RunID("f1", 1), model.RunWorking))
			return h
		}, cancelF1},
		{"CH-90_a_hold_on_ordinary_tasks", func(t *testing.T) *harness {
			h := newHarness(t, laneConfig())
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{ID: holdID, Project: projAlpha, Kind: model.HoldStop, Reason: "wait"})
				return err
			})
			h.addTask(ownerTask("t3"))
			h.addTask(ownerTask("t4"))
			h.start()
			return h
		}, func(ctx context.Context, h *harness) error {
			return h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, holdID) })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := 1
			for ; tc.movedAt(t, at); at++ {
			}
			if at < 3 {
				t.Errorf("the fill has %d places for a commit, want the ones before and after its order read", at-1)
			}
		})
	}
}

// movedAt fills once with the move of t4 before t3 and then the free committed at place at, checks that t4 starts
// first, and says whether the fill had that place.
func (tc moveThenFree) movedAt(t *testing.T, at int) (reached bool) {
	h := tc.setup(t)
	defer h.stop()
	h.quiet()
	if n := len(h.runs("t3")) + len(h.runs("t4")); n != 0 {
		t.Fatalf("runs of t3 and t4 = %d, want none before the free", n)
	}
	h.onLoop(func(ctx context.Context) {
		real := h.s.Admission.host
		h.s.Admission.host = &boundaryHost{admissionHost: real, at: at, commit: func() {
			reached = true
			if err := owner.New(h.st, noDeliver{}, nil).MoveTask(ctx, "t4", model.PlaceBefore, "t3"); err != nil {
				t.Errorf("move at place %d: %v", at, err)
			}
			if err := tc.free(ctx, h); err != nil {
				t.Errorf("free at place %d: %v", at, err)
			}
		}}
		if err := h.s.fill(ctx, h.alpha()); err != nil {
			t.Errorf("fill = %v, want nil", err)
		}
		h.s.Admission.host = real
	})
	if !reached {
		return false
	}
	h.until(func() bool { return len(h.runs("t3"))+len(h.runs("t4")) > 0 })
	h.quiet()
	if t3, t4 := len(h.runs("t3")), len(h.runs("t4")); t3 != 0 || t4 != 1 {
		t.Errorf("commit at place %d: runs of t3 = %d, of t4 = %d; want only t4, moved before t3 before the free", at, t3, t4)
	}
	return true
}

// see SCENARIOS CH-90, CH-8
func TestPickInOrderFailsClosed(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("CH-90_an_unreadable_order_before_the_pick_starts_nothing", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{})
		host.viewErr = errUnitStore
		_, ok, err := ad.pickInOrder(t.Context(), p, func(context.Context, config.Project) (model.Task, bool, error) {
			t.Error("the pick ran without a readable order")
			return model.Task{}, true, nil
		})
		if ok || !errors.Is(err, errUnitStore) {
			t.Errorf("pickInOrder = %v, %v; want %v", ok, err, errUnitStore)
		}
	})
	t.Run("CH-90_an_unreadable_order_after_the_pick_starts_nothing", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{})
		_, ok, err := ad.pickInOrder(t.Context(), p, func(context.Context, config.Project) (model.Task, bool, error) {
			host.viewErr = errUnitStore
			return model.Task{ID: "t3"}, true, nil
		})
		if ok || !errors.Is(err, errUnitStore) {
			t.Errorf("pickInOrder = %v, %v; want %v", ok, err, errUnitStore)
		}
	})
}

// see SCENARIOS CH-90, FP-20
func TestPausedLanePickFailsClosed(t *testing.T) {
	parallel(t)
	for name, breakRead := range map[string]func(h *harness, host *fakeAdmissionHost){
		"the_lane_tasks": func(h *harness, host *fakeAdmissionHost) {
			host.viewErr = errUnitStore
			h.s.Admission.host = host
		},
		"the_lane_holders": func(h *harness, _ *fakeAdmissionHost) {
			if err := h.exec(h.t.Context(), `ALTER TABLE lane_slots RENAME TO lane_slots_aside`); err != nil {
				h.t.Error(err)
			}
		},
	} {
		t.Run("CH-90_unreadable_"+name+"_after_the_lane_pick_start_nothing", func(t *testing.T) {
			h := newHarness(t, laneConfig())
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldStop, Reason: "wait"})
				return err
			})
			h.laneTask("t3")
			h.start()
			h.quiet()
			h.stop()
			h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, "h1") })
			real, broken := h.s.Admission.host, false
			h.s.Admission.host = &boundaryHost{admissionHost: real, at: 3, commit: func() {
				broken = true
				breakRead(h, &fakeAdmissionHost{})
			}}
			_, ok, err := h.s.pausedLaneTask(t.Context(), h.alpha())
			if ok || err == nil || !broken {
				t.Errorf("pausedLaneTask = %v, %v, read broken = %v; want a read error", ok, err, broken)
			}
		})
	}
}
