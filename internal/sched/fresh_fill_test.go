package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// maxBegins is the begins of one task after which a fill counts as spinning and ends with errSpin.
const maxBegins = 3

var errSpin = errors.New("the fill begins the same task again and again")

// freshHost holds task f1 for a fresh review on the real scheduler and records every begin and quota check.
type freshHost struct {
	admissionHost
	s *Scheduler
	// quiet leaves the hold unmarked, so only the fill itself can know that f1 did not start.
	quiet bool
	// quota makes the quota gate hold f1 instead of the review.
	quota  bool
	begins []model.TaskID
}

func (f *freshHost) record(id model.TaskID) error {
	f.begins = append(f.begins, id)
	n := 0
	for _, b := range f.begins {
		if b == id {
			n++
		}
	}
	if n > maxBegins {
		return errSpin
	}
	return nil
}

func (f *freshHost) quotaGate(ctx context.Context, p config.Project, task model.Task) (bool, error) {
	if f.quota && task.ID == "f1" {
		return false, f.record(task.ID)
	}
	return f.admissionHost.quotaGate(ctx, p, task)
}

func (f *freshHost) continueFresh(ctx context.Context, p config.Project, task model.Task) (continued, error) {
	if err := f.record(task.ID); err != nil {
		return continued{}, err
	}
	if task.ID != "f1" {
		return f.admissionHost.continueFresh(ctx, p, task)
	}
	if !f.quiet {
		f.s.fresh.hold[task.ID] = true
	}
	return continued{held: true}, nil
}

// heldFill is a project whose lane task f1 is held at its start while f2 and project gamma's g1 are ready.
type heldFill struct {
	name  string
	host  freshHost
	setup func(ctx context.Context, h *harness, tx *store.Tx) error
	// next is the task of alpha that starts in the same step, empty for none.
	next model.TaskID
	// full runs a task in every slot of alpha before the step.
	full bool
}

// see SCENARIOS OC-72
func TestFillPassesOverAHeldLaneTask(t *testing.T) {
	parallel(t)
	stop := func(_ context.Context, h *harness, _ *store.Tx) error {
		h.s.stopped[projAlpha] = true
		return nil
	}
	startNow := func(ctx context.Context, _ *harness, tx *store.Tx) error {
		return errors.Join(tx.SetTaskStartNow(ctx, "f1"), tx.SetTaskStartNow(ctx, "f2"))
	}
	ciHold := func(ctx context.Context, _ *harness, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: "red base", FixTask: "f1"})
		return err
	}
	for _, tc := range []heldFill{
		{name: "in_an_active_project", next: "f2"},
		{name: "in_a_paused_project", setup: stop, next: "f2"},
		{name: "started_now_by_the_owner", setup: startNow, next: "f2"},
		{name: "that_fixes_a_ci_hold_past_a_full_lane", setup: ciHold, full: true},
		{name: "without_a_mark_in_an_active_project", host: freshHost{quiet: true}, next: "f2"},
		{name: "without_a_mark_in_a_paused_project", host: freshHost{quiet: true}, setup: stop, next: "f2"},
		{name: "without_a_mark_started_now", host: freshHost{quiet: true}, setup: startNow, next: "f2"},
		{name: "by_the_quota_gate_in_an_active_project", host: freshHost{quota: true}, next: "f2"},
		{name: "by_the_quota_gate_in_a_paused_project", host: freshHost{quota: true}, setup: stop, next: "f2"},
		{name: "by_the_quota_gate_started_now", host: freshHost{quota: true}, setup: startNow, next: "f2"},
	} {
		t.Run("OC-72_a_lane_task_held_"+tc.name+"_is_begun_once_and_the_step_goes_on", tc.run)
	}
}

func (tc heldFill) run(t *testing.T) {
	cfg := laneConfig()
	cfg.Projects = append(cfg.Projects, gammaProject(config.HostLocal))
	h := newHarness(t, cfg)
	h.start()
	if tc.full {
		h.startOwner("a1")
		for _, id := range []model.TaskID{"r1", "r2"} {
			h.laneTask(id)
			h.until(h.runIn(RunID(id, 1), model.RunWorking))
		}
	}
	h.noBackground()
	host := tc.host
	began := map[model.TaskID]int{}
	admitted := map[model.TaskID]int{}
	h.onLoop(func(ctx context.Context) {
		if err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tc.queue(ctx, h, tx) }); err != nil {
			t.Errorf("queue the tasks: %v", err)
			return
		}
		host.admissionHost, host.s = h.s.Admission.host, h.s
		h.s.Admission.host = &host
		defer func() { h.s.Admission.host = host.admissionHost }()
		if err := h.s.dispatch(ctx); err != nil {
			t.Errorf("dispatch = %v, want nil", err)
		}
		for _, id := range []model.TaskID{"f1", "f2", "g1"} {
			began[id], admitted[id] = len(h.runs(id)), len(h.eventsOf(id, model.EventFixAdmitted))
		}
	})
	want := map[model.TaskID]int{"f1": 0, "f2": 0, "g1": 1}
	wantAdmitted := map[model.TaskID]int{"f1": 0, "f2": 0, "g1": 0}
	wantBegins := []model.TaskID{"f1"}
	if tc.next != "" {
		want[tc.next], wantAdmitted[tc.next] = 1, 1
		wantBegins = append(wantBegins, tc.next)
	}
	wantBegins = append(wantBegins, "g1")
	if diff := cmp.Diff(wantBegins, host.begins); diff != "" {
		t.Errorf("OC-72: begins of one step (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, began); diff != "" {
		t.Errorf("OC-72: runs after one step (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantAdmitted, admitted); diff != "" {
		t.Errorf("OC-72: fix_admitted events after one step (-want +got):\n%s", diff)
	}
}

// queue writes the ready tasks f1, f2 and g1 and the setup of the case.
func (tc heldFill) queue(ctx context.Context, h *harness, tx *store.Tx) error {
	for _, id := range []model.TaskID{"f1", "f2", "g1"} {
		task := ownerTask(id)
		task.Project, task.FixLane, task.Shape = projAlpha, true, model.ShapePR
		if id == "g1" {
			task.Project, task.FixLane = projGamma, false
		}
		if err := tx.CreateTask(ctx, task); err != nil {
			return err
		}
	}
	if tc.setup == nil {
		return nil
	}
	return tc.setup(ctx, h, tx)
}

// see SCENARIOS OC-72, OC-64, OC-67
func TestResumedLaneTaskAfterItsFreshReview(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name          string
		paused, ready bool
	}{
		{"in_an_active_project_starts_on_a_ready_review", false, true},
		{"in_a_paused_project_starts_on_a_ready_review", true, true},
		{"in_an_active_project_pauses_on_a_not_ready_review", false, false},
		{"in_a_paused_project_pauses_on_a_not_ready_review", true, false},
	} {
		t.Run("OC-72_a_resumed_lane_task_"+tc.name, func(t *testing.T) {
			r, rv := freshRig(t, 0, nil)
			if tc.paused {
				r.tx(func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.RequestPause(ctx, projAlpha)
					return err
				})
				r.addTask(ownerTask("a1")) // its start consumes the request, so the project is paused
			}
			r.laneTask("f1")
			r.start()
			r.until(r.runIn(RunID("f1", 1), model.RunWorking))
			r.pauseOnReview(r.run(RunID("f1", 1)))
			want := 1
			if tc.ready {
				rv.setReadyFrom(2)
				rv.setPosts(greenAt("h1"))
				want = 2
			}
			r.resumeTask("f1")
			if tc.ready {
				r.until(r.runIn(RunID("f1", 2), model.RunWorking))
				if got := r.startSpec(AgentName("f1", 2)).Prompt; !strings.Contains(got, "and the review is ready") {
					t.Errorf("OC-64: worker prompt lacks the ready note:\n%s", got)
				}
			} else {
				r.until(func() bool { return len(rv.reviewed()) == 2 })
				r.until(r.taskIn("f1", model.TaskPaused))
			}
			r.quiet()
			if got := len(r.eventsOf("f1", model.EventFixAdmitted)); got != want {
				t.Errorf("OC-72: fix_admitted events = %d, want %d: one per started run", got, want)
			}
			if got := rv.reviewed(); !slices.Equal(got, []string{"h1", "h1"}) {
				t.Errorf("OC-64: reviewed heads = %q, want h1 twice", got)
			}
		})
	}
}
