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

// see SCENARIOS CH-91, CH-92: with serial_parallel optimistic the snapshot lets an overlapping task through below
// max_parallel holders and names their count at it.
func TestSnapshotSerialOptimisticWaiting(t *testing.T) {
	src := []string{"src/**"}
	for _, tc := range []struct {
		name  string
		slots int
		want  string
	}{
		{"CH-91_an_overlapping_task_does_not_wait_below_max_parallel", 3, ""},
		{"CH-92_a_task_at_max_parallel_names_the_holders", 2,
			"waits on a1: serial project, 2 tasks hold it, max_parallel reached"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) {
				c.ProjectInfo = func(project string) (wire.ProjectInfo, error) {
					info, err := serialInfo(true)(project)
					if project == projAlpha {
						info.SerialParallel, info.MaxParallel = wire.SerialParallelOptimistic, tc.slots
					}
					return info, err
				}
			})
			seedWait(t, e, model.Task{ID: "a1", State: model.TaskRunning, AllowedPaths: src},
				model.Task{ID: "a2", State: model.TaskRunning, AllowedPaths: src}, model.Task{ID: "a3", AllowedPaths: src})
			snap := snapshot(t, e)
			if got := projectInfoOf(t, snap, projAlpha).SerialParallel; got != "optimistic" {
				t.Errorf("project_info.serial_parallel = %q, want optimistic", got)
			}
			got := ""
			if w := waitingOf(t, snap, "a3"); w != nil {
				got = w.Text
			}
			if got != tc.want {
				t.Errorf("a3 waiting = %q, want %q", got, tc.want)
			}
		})
	}
}

// see SCENARIOS CH-64, CH-68: with serial_parallel lanes the snapshot carries each task's lane, lets a task of a free
// lane through and names the busy lane.
func TestSnapshotSerialLanesWaiting(t *testing.T) {
	e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = lanesInfo })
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

// lanesInfo is serialInfo with serial_parallel lanes: a ui lane and the default lane backend.
func lanesInfo(project string) (wire.ProjectInfo, error) {
	info, err := serialInfo(true)(project)
	if project == projAlpha {
		info.SerialParallel, info.Lanes, info.DefaultLane = wire.SerialParallelLanes, []string{"ui", laneBackend},
			laneBackend
	}
	return info, err
}

// see SCENARIOS CH-77: the snapshot frees the lane of a holder that waits on the owner by the scheduler's rule.
func TestSnapshotLaneOfParkedHolder(t *testing.T) {
	verdict := func(v model.Verdict) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			detail, attrs, err := model.GateVerdict{State: v, PR: 159, Summary: "ci"}.Record()
			if err != nil {
				return err
			}
			_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
				Detail: detail, Attrs: attrs})
			return err
		}
	}
	const busy = "waits on a1: lane ui busy"
	for _, tc := range []struct {
		name      string
		state     model.TaskState
		retryable bool
		givenUp   bool
		seed      func(context.Context, *store.Tx) error
		want      string
	}{
		{name: "a_paused_holder_with_a_red_gate_frees_its_lane", state: model.TaskPaused, seed: verdict(model.VerdictRed)},
		{name: "a_needs_owner_holder_with_a_red_gate_frees_its_lane", state: model.TaskNeedsOwner,
			seed: verdict(model.VerdictRed)},
		{name: "a_paused_holder_with_a_green_gate_keeps_its_lane", state: model.TaskPaused,
			seed: verdict(model.VerdictGreen), want: busy},
		{name: "a_needs_owner_holder_with_a_green_gate_keeps_its_lane", state: model.TaskNeedsOwner,
			seed: verdict(model.VerdictGreen), want: busy},
		{name: "a_given_up_merge_with_a_green_gate_frees_its_lane", state: model.TaskNeedsOwner, givenUp: true,
			seed: verdict(model.VerdictGreen)},
		{name: "a_retryable_pause_keeps_its_lane", state: model.TaskPaused, retryable: true,
			seed: verdict(model.VerdictRed), want: busy},
		{name: "a_pause_on_a_fix_keeps_its_lane", state: model.TaskPaused, want: busy,
			seed: func(ctx context.Context, tx *store.Tx) error {
				return tx.AddSuspectWait(ctx, projAlpha, "internal/x/x_test.go", "a1")
			}},
		{name: "an_unreadable_verdict_keeps_its_lane", state: model.TaskPaused, want: busy,
			seed: func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
					Detail: "garbage"})
				return err
			}},
	} {
		t.Run("CH-77_"+tc.name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = lanesInfo })
			seedWait(t, e, model.Task{ID: "a1", State: model.TaskGating, Lane: "ui"}, model.Task{ID: "a2", Lane: "ui"})
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tc.seed(ctx, tx); err != nil {
					return err
				}
				if tc.givenUp {
					return tx.SetTaskStateAttrs(ctx, "a1", tc.state, "asks the owner", model.Attrs{
						model.AttrMergeGivenUp: model.AttrTrue, model.AttrStopCause: string(model.StopOther)})
				}
				return tx.SetTaskStateCause(ctx, "a1", tc.state, stopCause(tc.retryable), "asks the owner")
			})
			got := ""
			if w := waitingOf(t, snapshot(t, e), "a2"); w != nil {
				got = w.Text
			}
			if got != tc.want {
				t.Errorf("a2 waiting = %q, want %q", got, tc.want)
			}
		})
	}
}

// stopCause is the cause of a stop a retry can or cannot clear.
func stopCause(retryable bool) model.StopCause {
	if retryable {
		return model.StopTransient
	}
	return model.StopOther
}
