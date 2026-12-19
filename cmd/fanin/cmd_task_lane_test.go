package main

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The lanes and the lane-less project of the lane tests.
const (
	testLaneBackend = "backend"
	projOther       = "beta"
)

// testLanes is the lane check of the owner daemon of the CLI tests: alpha has the lanes ui and backend.
func testLanes(_, lane string) error {
	if lane != "ui" && lane != testLaneBackend {
		return fmt.Errorf("lane %q is no lane of alpha; use one of ui, backend", lane)
	}
	return nil
}

// see SCENARIOS CH-66: fanin task lane re-tags a queued task.
func TestTaskLaneCommand(t *testing.T) {
	queued := func(t *testing.T, st *store.Store) {
		t.Helper()
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "second task", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("CH-66_a_queued_task_takes_the_new_lane", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		queued(t, st)
		code, out, errOut := ownerRun(t, url, argTask, taskLane, "a2", "ui")
		if code != cli.ExitOK || out != "a2: lane ui\n" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
		}
		if task, err := st.Task(context.Background(), "a2"); err != nil || task.Lane != "ui" {
			t.Errorf("a2 lane = %q %v, want ui", task.Lane, err)
		}
	})
	t.Run("CH-66_an_unknown_lane_exits_2", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		queued(t, st)
		if code, _, errOut := ownerRun(t, url, argTask, taskLane, "a2", "web"); code != cli.ExitUsage ||
			!strings.Contains(errOut, "ui, backend") {
			t.Errorf("exit %d, stderr %q; want 2 naming the lanes", code, errOut)
		}
	})
	t.Run("CH-66_a_running_task_is_refused", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		if code, _, errOut := ownerRun(t, url, argTask, taskLane, "a1", "ui"); code != cli.ExitError ||
			!strings.Contains(errOut, "a1") {
			t.Errorf("exit %d, stderr %q; want 1 naming the task", code, errOut)
		}
	})
	t.Run("CH-66_usage_errors", func(t *testing.T) {
		for _, args := range [][]string{{argTask, taskLane}, {argTask, taskLane, "a1"},
			{argTask, taskLane, "a1", "ui", "x"}, {argTask, taskLane, "--x", "ui"}} {
			if code, _, _ := runArgs(t, defaultRegistry, nil, args...); code != cli.ExitUsage {
				t.Errorf("%v: exit %d, want %d", args, code, cli.ExitUsage)
			}
		}
	})
}

// see SCENARIOS CH-68: fanin status shows one line per lane of a serial_parallel lanes project.
func TestRenderLanes(t *testing.T) {
	snap := wire.Snapshot{
		ProjectInfo: []wire.ProjectInfo{{Name: projAlpha, SerialParallel: wire.SerialParallelLanes,
			Lanes: []string{"ui", testLaneBackend}, DefaultLane: testLaneBackend}, {Name: projOther}},
		Tasks: []wire.Task{
			{ID: "a1", Project: projAlpha, State: string(model.TaskRunning), Lane: "ui"},
			{ID: "a2", Project: projAlpha, State: string(model.TaskQueued), Lane: "ui"},
			{ID: "a3", Project: projAlpha, State: string(model.TaskQueued), Lane: "ui"},
			{ID: "a4", Project: projAlpha, State: string(model.TaskQueued)},
			{ID: "a5", Project: projAlpha, State: string(model.TaskRunning), FixLane: true},
			{ID: "a6", Project: projAlpha, State: string(model.TaskBacklog), Lane: testLaneBackend},
		},
		Board: []wire.BoardProject{{Project: projAlpha, Next: []wire.BoardTask{
			{ID: "a2", Blocked: true, Reason: "waits on a1: lane ui busy"},
			{ID: "a3", Blocked: true, Reason: "waits on a1: lane ui busy"}}}},
	}
	want := overviewIndent + "lane ui: a1 running; 2 queued, a2 waits on a1: lane ui busy\n" +
		overviewIndent + "lane backend: free; 1 queued\n"
	if d := cmp.Diff(want, renderLanes(snap, projAlpha)); d != "" {
		t.Errorf("lanes (-want +got):\n%s", d)
	}
	if got := renderLanes(snap, projOther); got != "" {
		t.Errorf("lanes of beta = %q, want none", got)
	}
	if got := renderLanes(snap, "gone"); got != "" {
		t.Errorf("lanes of an unknown project = %q, want none", got)
	}
}

// see SCENARIOS CH-68: fanin task list names the lane of a task that has one.
func TestPrintTasksLane(t *testing.T) {
	var buf bytes.Buffer
	printTasks(cli.Output{Out: &buf}, []wire.Task{{ID: "a1", Project: projAlpha, State: string(model.TaskQueued), Title: "x", Lane: "ui"},
		{ID: "a2", Project: projAlpha, State: string(model.TaskQueued), Title: "y"}})
	want := "a1\talpha\tqueued\tx\tlane ui\na2\talpha\tqueued\ty\n"
	if d := cmp.Diff(want, buf.String()); d != "" {
		t.Errorf("task list (-want +got):\n%s", d)
	}
}
