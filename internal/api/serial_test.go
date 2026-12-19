package api

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// serialInfo is testProjectInfo with alpha serial or not, and room for two active PRs.
func serialInfo(serial bool) ProjectResolver {
	return func(project string) (wire.ProjectInfo, error) {
		info, err := testProjectInfo(project)
		if project == projAlpha {
			info.MaxActivePRs, info.Serial = 2, serial
		}
		return info, err
	}
}

// see SCENARIOS CH-58: the snapshot names the asking task that holds a serial project, PR or not.
func TestSnapshotSerialWaiting(t *testing.T) {
	asking := model.Task{ID: "a1", State: model.TaskRunning}
	for _, tc := range []struct {
		name   string
		serial bool
		want   string
	}{
		{"CH-58_an_asking_task_without_a_PR_holds_a_serial_project", true,
			"waits on a1: serial project, one task at a time through its merge"},
		{"CH-59_without_serial_the_next_task_does_not_wait", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = serialInfo(tc.serial) })
			seedWait(t, e, asking, model.Task{ID: "a2"})
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "asks the owner")
			})
			snap := snapshot(t, e)
			if got := projectInfoOf(t, snap, projAlpha).Serial; got != tc.serial {
				t.Errorf("project_info.serial = %v, want %v", got, tc.serial)
			}
			w := waitingOf(t, snap, "a2")
			if tc.want == "" {
				if w != nil {
					t.Errorf("a2 waiting = %+v, want none", w)
				}
				return
			}
			if w == nil || w.Kind != string(model.WaitActivePR) || w.Text != tc.want {
				t.Errorf("a2 waiting = %+v, want kind %s, text %q", w, model.WaitActivePR, tc.want)
			}
		})
	}
}

// see SCENARIOS CH-60: with serial_parallel disjoint the snapshot lets a disjoint task through and names the overlap.
func TestSnapshotSerialDisjointWaiting(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) {
		c.ProjectInfo = func(project string) (wire.ProjectInfo, error) {
			info, err := serialInfo(true)(project)
			if project == projAlpha {
				info.SerialParallel = "disjoint"
			}
			return info, err
		}
	})
	seedWait(t, e, model.Task{ID: "a1", State: model.TaskRunning, AllowedPaths: []string{"src/**"}},
		model.Task{ID: "a2", AllowedPaths: []string{"src/a.vue"}}, model.Task{ID: "a3", AllowedPaths: []string{"web/"}})
	snap := snapshot(t, e)
	if got := projectInfoOf(t, snap, projAlpha).SerialParallel; got != "disjoint" {
		t.Errorf("project_info.serial_parallel = %q, want disjoint", got)
	}
	want := "waits on a1: paths overlap a1, which holds the serial project"
	if w := waitingOf(t, snap, "a2"); w == nil || w.Kind != string(model.WaitActivePR) || w.Text != want {
		t.Errorf("a2 waiting = %+v, want text %q", w, want)
	}
	if w := waitingOf(t, snap, "a3"); w != nil {
		t.Errorf("a3 waiting = %+v, want none: its paths are disjoint", w)
	}
}

// see SCENARIOS CH-64, CH-68: with serial_parallel lanes the snapshot carries each task's lane, lets a task of a free
// lane through and names the busy lane.
func TestSnapshotSerialLanesWaiting(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) {
		c.ProjectInfo = func(project string) (wire.ProjectInfo, error) {
			info, err := serialInfo(true)(project)
			if project == projAlpha {
				info.SerialParallel, info.Lanes, info.DefaultLane = wire.SerialParallelLanes, []string{"ui", laneBackend},
					laneBackend
			}
			return info, err
		}
	})
	seedWait(t, e, model.Task{ID: "a1", State: model.TaskRunning, Lane: "ui"}, model.Task{ID: "a2", Lane: "ui"},
		model.Task{ID: "a3", Lane: laneBackend})
	snap := snapshot(t, e)
	if got := projectInfoOf(t, snap, projAlpha); got.SerialParallel != wire.SerialParallelLanes || got.DefaultLane != laneBackend {
		t.Errorf("project_info = %+v, want serial_parallel lanes with the default lane backend", got)
	}
	want := "waits on a1: lane ui busy"
	if w := waitingOf(t, snap, "a2"); w == nil || w.Kind != string(model.WaitActivePR) || w.Text != want ||
		w.Short != "lane ui busy" {
		t.Errorf("a2 waiting = %+v, want text %q", w, want)
	}
	if w := waitingOf(t, snap, "a3"); w != nil {
		t.Errorf("a3 waiting = %+v, want none: its lane is free", w)
	}
	lanes := map[string]string{}
	for _, task := range snap.Tasks {
		lanes[task.ID] = task.Lane
	}
	if lanes["a1"] != "ui" || lanes["a2"] != "ui" || lanes["a3"] != laneBackend {
		t.Errorf("snapshot lanes = %v, want a1 ui, a2 ui, a3 backend", lanes)
	}
}

// laneBackend is the default lane of the lane snapshot test.
const laneBackend = "backend"
