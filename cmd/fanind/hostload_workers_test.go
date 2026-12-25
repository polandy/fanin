package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

// runOf stores a run in state of a new task of project in task state (queued when empty), on host, started now.
func (r *loadRig) runOf(project, host string, task model.TaskState, state model.RunState) model.Task {
	r.t.Helper()
	r.n++
	k := model.Task{ID: model.TaskID(project + "-" + string(rune('a'+r.n))), Project: project, Title: "work",
		Shape: model.ShapePR, State: task}
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, k); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: sched.RunID(k.ID, 1), TaskID: k.ID, Number: 1, State: state,
			Worker: model.Worker{Host: host}})
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return k
}

// see SCENARIOS LD-24: a run whose task gates, is parked or waits for the owner holds no worker slot of its host.
func TestLD24OnlyRunsThatHoldASlotAreWorkers(t *testing.T) {
	for _, idle := range []model.TaskState{model.TaskGating, model.TaskNeedsOwner, model.TaskPaused,
		model.TaskPostMerge} {
		t.Run("LD-24_"+string(idle), func(t *testing.T) {
			r := newLoadRig(t, config.PlacementObserve)
			r.runOf(loadLocal, "", idle, model.RunWorking)
			r.runOf(loadLocal, "", idle, model.RunStalled)
			r.restart()
			if v := r.k.State(config.HostLocal); v.Measure == model.HostMeasureWorkers {
				t.Errorf("local after a restart = %+v, want no worker counted", v)
			}
			r.k.step(t.Context())
			if v := r.k.State(config.HostLocal); v.State != model.HostLoadRoom {
				t.Errorf("local = %+v, want room with two %s runs on a host of 2 workers", v, idle)
			}
			r.runOf(loadLocal, "", model.TaskRunning, model.RunWorking)
			r.runOf(loadLocal, "", model.TaskRunning, model.RunStarting)
			r.k.step(t.Context())
			v := r.k.State(config.HostLocal)
			if v.State != model.HostLoadFull || v.Measure != model.HostMeasureWorkers || v.Value != 2 || v.Limit != 2 {
				t.Errorf("local = %+v, want full with 2 of 2 working runs", v)
			}
		})
	}
}

// see SCENARIOS LD-24: a live run whose task cannot be read counts as a worker; an ended one does not.
func TestLD24ARunWithoutItsTaskIsAWorker(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  store.HostRun
		want bool
	}{
		{"no_task", store.HostRun{Live: true, RunState: model.RunWorking}, true},
		{"unknown_task_state", store.HostRun{Live: true, RunState: model.RunWorking, TaskState: "later"}, true},
		{"a_working_task", store.HostRun{Live: true, RunState: model.RunStalled, TaskState: model.TaskRunning}, true},
		{"a_gating_task", store.HostRun{Live: true, RunState: model.RunWorking, TaskState: model.TaskGating}, false},
		{"ended", store.HostRun{RunState: model.RunSucceeded, TaskState: model.TaskRunning}, false},
	} {
		t.Run("LD-24_"+tc.name, func(t *testing.T) {
			if got := holdsSlot(tc.run); got != tc.want {
				t.Errorf("holdsSlot(%+v) = %v, want %v", tc.run, got, tc.want)
			}
		})
	}
}

// see SCENARIOS LD-24: workers that cannot be counted are logged and no change of state is recorded.
func TestLD24UncountedWorkersRecordNoChange(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	var logged bytes.Buffer
	r.k.d.Log = slog.New(slog.NewTextHandler(&logged, nil))
	r.reads(idle)
	if err := r.st.Close(); err != nil {
		t.Fatal(err)
	}
	r.reads(busy, busy, busy, busy)
	if v := r.k.State(loadHost); v.State != model.HostLoadFull {
		t.Fatalf("state = %+v, want the readings judged without the store", v)
	}
	r.k.mu.Lock()
	recorded := r.k.entry(loadHost).recorded
	r.k.mu.Unlock()
	if recorded != model.HostLoadRoom {
		t.Errorf("recorded = %s, want room: no change is recorded without the workers", recorded)
	}
	if !strings.Contains(logged.String(), "the live workers of a host are not counted") {
		t.Errorf("log = %q, want the uncounted workers", logged.String())
	}
}

// see SCENARIOS LD-22: three busy readings keep the host's room, the fourth makes it full with one event.
func TestLD22OneEventWhenTheLoadLasts(t *testing.T) {
	r := newLoadRig(t, config.PlacementObserve)
	r.reads(busy, busy, busy, idle)
	r.wantMoves("host-a unknown>room")
	r.reads(busy, busy, busy, busy, busy)
	r.wantMoves("host-a unknown>room", "host-a room>full")
	if v := r.k.State(loadHost); !strings.Contains(v.Words(), " for 2 min,") {
		t.Errorf("words = %q, want the time the load lasted", v.Words())
	}
	evs := r.events()
	if d := evs[len(evs)-1].Detail; !strings.Contains(d, "room -> full") || !strings.Contains(d, " for 1.5 min,") {
		t.Errorf("detail = %q, want the change with the time the load lasted", d)
	}
}
