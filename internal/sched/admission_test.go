package sched

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fakeAdmissionHost is the part of the scheduler an Admission test calls; any other host call panics on the nil
// embedded interface, so a test fails loudly when the admission reaches further than it should.
type fakeAdmissionHost struct {
	admissionHost
	v       projectView
	viewErr error
	waits   map[model.TaskID]*slotWait
	gates   map[model.TaskID]gate.State
	stopped map[string]bool
	// The dispatch seam: the projects, the ones held, the fills and holds it asked for.
	projects  []config.Project
	held      map[string]bool
	limited   bool
	fillErr   map[string]error
	filled    []string
	holds     []string
	pausedAll bool
	lane      int
	live      int
}

func (f *fakeAdmissionHost) logFor(string, model.TaskID, model.RunID) *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func (*fakeAdmissionHost) fallbackOf(_ model.TaskID, kind string) (string, *config.QuotaCandidate) {
	return kind, nil
}

func (f *fakeAdmissionHost) view(context.Context, config.Project) (projectView, error) {
	return f.v, f.viewErr
}
func (f *fakeAdmissionHost) drainHolds(context.Context, config.Project, model.Run) (bool, error) {
	return false, nil
}
func (f *fakeAdmissionHost) startNows(context.Context) (map[model.TaskID]bool, error) {
	return nil, nil
}
func (f *fakeAdmissionHost) slotWaiting() map[model.TaskID]*slotWait { return f.waits }
func (f *fakeAdmissionHost) gateStates() map[model.TaskID]gate.State { return f.gates }
func (f *fakeAdmissionHost) stoppedProjects() map[string]bool        { return f.stopped }

func (f *fakeAdmissionHost) projectList() []config.Project { return f.projects }
func (f *fakeAdmissionHost) errHeld(project string) bool   { return f.held[project] }
func (f *fakeAdmissionHost) quotaUntil() (time.Time, bool) { return time.Time{}, f.limited }
func (f *fakeAdmissionHost) paused(string) bool            { return f.pausedAll }
func (f *fakeAdmissionHost) fillGapped(_ context.Context, p config.Project) error {
	f.filled = append(f.filled, p.Name)
	return f.fillErr[p.Name]
}

func (f *fakeAdmissionHost) holdProject(_ context.Context, project string, _ *slog.Logger, _ error) {
	f.holds = append(f.holds, project)
}

func (f *fakeAdmissionHost) checkLiveness(context.Context) error { f.live++; return nil }
func (f *fakeAdmissionHost) checkInvariants(context.Context, config.Project) (bool, error) {
	return false, nil
}
func (f *fakeAdmissionHost) fillFirst(context.Context, config.Project) error {
	return nil
}

func (f *fakeAdmissionHost) fillPausedLane(context.Context, config.Project) error {
	f.lane++
	return nil
}

func newUnitAdmission(t *testing.T, d Deps) (*Admission, *fakeAdmissionHost) {
	t.Helper()
	if d.Clock == nil {
		d.Clock = clock.NewManual(epoch)
	}
	host := &fakeAdmissionHost{waits: map[model.TaskID]*slotWait{}, gates: map[model.TaskID]gate.State{},
		stopped: map[string]bool{}}
	ad := newAdmission(&d, host)
	return &ad, host
}

// liveView is a project view of one running task on slot 1 and one owner-waiting task on slot 2.
func liveView() projectView {
	return projectView{
		tasks: []model.Task{
			{ID: "a1", Project: projAlpha, Title: "one", State: model.TaskRunning},
			{ID: "b1", Project: projAlpha, Title: "projects", State: model.TaskNeedsOwner},
		},
		runs: map[model.TaskID][]model.Run{
			"a1": {{ID: RunID("a1", 1), TaskID: "a1", State: model.RunWorking, Slot: 1}},
			"b1": {{ID: RunID("b1", 1), TaskID: "b1", State: model.RunWorking, Slot: 2}},
		},
	}
}

// eventsOf lists the events of type typ in st.
func eventsOf(t *testing.T, st *store.Store, typ model.EventType) []model.Event {
	t.Helper()
	evs, err := st.EventsAfter(t.Context(), 0, EventBatch)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// see SCENARIOS FP-12, FP-2
func TestAdmissionDispatch(t *testing.T) {
	projects := []config.Project{{Name: projAlpha}, {Name: projBash}, {Name: "gamma"}}
	t.Run("FP-12_a_failed_fill_holds_only_its_project", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{})
		host.projects, host.held = projects, map[string]bool{"gamma": true}
		host.fillErr = map[string]error{projAlpha: errUnitStore}
		if err := ad.dispatch(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !cmp.Equal(host.filled, []string{projAlpha, projBash}) || !cmp.Equal(host.holds, []string{projAlpha}) ||
			host.live != 1 {
			t.Errorf("filled %v, held %v, liveness %d; want alpha and beta filled, alpha held, one check",
				host.filled, host.holds, host.live)
		}
	})
	t.Run("FP-12_a_stop_ends_the_dispatch_without_a_hold", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{})
		host.projects, host.fillErr = projects, map[string]error{projAlpha: context.Canceled}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := ad.dispatch(ctx); !errors.Is(err, context.Canceled) || len(host.holds) != 0 {
			t.Errorf("dispatch = %v, held %v; want the stop and no hold", err, host.holds)
		}
	})
	t.Run("FP-12_a_usage_limit_fills_no_project", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{})
		host.projects, host.limited = projects, true
		if err := ad.dispatch(t.Context()); err != nil || len(host.filled) != 0 || host.live != 1 {
			t.Errorf("dispatch = %v, filled %v, liveness %d; want nothing filled and the check run", err,
				host.filled, host.live)
		}
	})
	t.Run("FP-2_a_pausedAllproject_starts_no_new_worker", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		host.pausedAll = true
		if err := ad.fill(t.Context(), config.Project{Name: projAlpha, MaxParallel: 1}); err != nil || host.lane != 1 {
			t.Errorf("fill = %v with %d lane fills; want nil and only the paused lane filled", err, host.lane)
		}
	})
}

// see SCENARIOS AW-30, CH-63, FP-12
func TestAdmissionLoad(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("AW-30_an_owner_waiting_run_keeps_its_slot_number_but_counts_against_no_slot", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{Store: openStore(t)})
		host.v = liveView()
		ad.picking["c1"] = reservation{project: projAlpha, slot: 3}
		ad.picking["x1"] = reservation{project: projBash, slot: 4}
		l, err := ad.load(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		if l.busy != 2 || !l.used[1] || !l.used[2] || !l.used[3] || l.used[4] || len(l.taken) != 2 {
			t.Errorf("load = %+v; want a1 and the picker busy, slots 1 to 3 used, both titles taken", l)
		}
		if got := l.anySlot(); got != 4 {
			t.Errorf("anySlot = %d, want 4", got)
		}
	})
	t.Run("CH-63_a_full_project_has_no_free_slot_but_a_start_now_task_still_gets_one", func(t *testing.T) {
		l := load{used: map[int]bool{1: true}, slots: 1, reserved: 1}
		if got := l.free(2); got != 0 {
			t.Errorf("free(2) = %d, want 0 with one slot held and one reserved", got)
		}
		if got := l.anySlot(); got != 2 {
			t.Errorf("anySlot = %d, want 2", got)
		}
	})
	t.Run("FP-12_an_unreadable_view_is_an_error_never_a_free_slot", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{Store: openStore(t)})
		host.viewErr = errUnitStore
		if _, err := ad.load(t.Context(), p); !errors.Is(err, errUnitStore) {
			t.Errorf("load = %v, want %v", err, errUnitStore)
		}
	})
	t.Run("FP-12_unreadable_ended_slots_are_an_error", func(t *testing.T) {
		ad, _ := newUnitAdmission(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if _, err := ad.loadOf(t.Context(), p, liveView()); err == nil {
			t.Error("loadOf on a closed store = nil, want an error")
		}
	})
}

// see SCENARIOS CH-10, SF-29
func TestAdmissionAwaitSlot(t *testing.T) {
	p := config.Project{Name: projAlpha, MaxParallel: 1}
	ret := model.Run{ID: RunID("g1", 1), TaskID: "g1"}
	t.Run("CH-10_a_gate_return_without_a_free_slot_waits_and_records_the_wait_once", func(t *testing.T) {
		st := openStore(t)
		ad, host := newUnitAdmission(t, Deps{Store: st})
		host.v = liveView()
		for range 2 {
			waits, err := ad.awaitSlot(t.Context(), p, ret)
			if err != nil || !waits {
				t.Fatalf("awaitSlot = %v, %v; want a wait", waits, err)
			}
		}
		if _, ok := host.waits["g1"]; !ok || len(eventsOf(t, st, model.EventSlotWaitStarted)) != 1 {
			t.Errorf("waits %v, slot wait events %d; want g1 waiting and one event", host.waits,
				len(eventsOf(t, st, model.EventSlotWaitStarted)))
		}
		if _, ok := host.gates["g1"]; !ok {
			t.Error("gate state of g1 missing, want a fresh one for the re-read")
		}
		timers, err := st.ArmedTimers(t.Context())
		if err != nil || len(timers) == 0 || timers[0].Kind != gate.TimerPoll {
			t.Errorf("timers = %+v, %v; want the gate poll armed", timers, err)
		}
	})
	t.Run("CH-10_a_free_slot_ends_the_wait", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{Store: openStore(t)})
		host.waits["g1"] = &slotWait{}
		waits, err := ad.awaitSlot(t.Context(), config.Project{Name: projAlpha, MaxParallel: 3}, ret)
		if err != nil || waits {
			t.Fatalf("awaitSlot = %v, %v; want no wait", waits, err)
		}
		if _, ok := host.waits["g1"]; ok {
			t.Errorf("waits = %v, want g1's wait ended", host.waits)
		}
	})
	t.Run("CH-10_an_unreadable_store_is_an_error_never_a_wait", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		host.v = liveView()
		if waits, err := ad.awaitSlot(t.Context(), p, ret); err == nil || waits || len(host.waits) != 0 {
			t.Errorf("awaitSlot on a closed store = %v, %v with %v waiting; want an error", waits, err, host.waits)
		}
	})
}

// see SCENARIOS AW-33
func TestAdmissionBusyReason(t *testing.T) {
	run := model.Run{ID: RunID("a1", 1), TaskID: "a1"}
	t.Run("AW-33_a_live_lease_spares_the_silent_worker", func(t *testing.T) {
		st := openStore(t)
		seedTask(t, st, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		if _, err := st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "a1",
			Kind: model.LeaseVerify, Subject: "verify", Term: LeaseSlack}); err != nil {
			t.Fatal(err)
		}
		ad, _ := newUnitAdmission(t, Deps{Store: st})
		if got, err := ad.busyReason(t.Context(), "a1", run); err != nil || got != spareLease {
			t.Errorf("busyReason = %q, %v; want %q", got, err, spareLease)
		}
	})
	t.Run("AW-33_no_lease_and_no_probe_is_no_reason", func(t *testing.T) {
		ad, _ := newUnitAdmission(t, Deps{Store: openStore(t)})
		if got, err := ad.busyReason(t.Context(), "a1", run); err != nil || got != "" {
			t.Errorf("busyReason = %q, %v; want none", got, err)
		}
	})
	t.Run("AW-33_unreadable_leases_are_an_error_never_a_reason", func(t *testing.T) {
		ad, _ := newUnitAdmission(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if got, err := ad.busyReason(t.Context(), "a1", run); err == nil || got != "" {
			t.Errorf("busyReason on a closed store = %q, %v; want an error", got, err)
		}
	})
}

// see SCENARIOS PK-11, FP-2
func TestAdmissionRecords(t *testing.T) {
	p := config.Project{Name: projAlpha}
	t.Run("PK-11_a_model_pick_past_an_unusable_todo_file_is_counted", func(t *testing.T) {
		st := openStore(t)
		ad, _ := newUnitAdmission(t, Deps{Store: st})
		if err := ad.recordPickFallback(t.Context(), p, "a1", errUnitForge); err != nil {
			t.Fatal(err)
		}
		if evs := eventsOf(t, st, model.EventPickFallback); len(evs) != 1 || evs[0].TaskID != "a1" {
			t.Errorf("pick fallback events = %+v, want one of a1", evs)
		}
	})
	t.Run("PK-11_an_unwritable_store_is_an_error", func(t *testing.T) {
		ad, _ := newUnitAdmission(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if err := ad.recordPickFallback(t.Context(), p, "a1", nil); err == nil {
			t.Error("recordPickFallback on a closed store = nil, want an error")
		}
	})
	t.Run("FP-2_an_unwritable_store_consumes_no_pause", func(t *testing.T) {
		ad, host := newUnitAdmission(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		if paused, err := ad.consumePause(t.Context(), p, model.Task{ID: "a1"}); err == nil || paused ||
			host.stopped[projAlpha] {
			t.Errorf("consumePause on a closed store = %v, %v, stopped %v; want an error and no stop", paused, err,
				host.stopped)
		}
	})
}
