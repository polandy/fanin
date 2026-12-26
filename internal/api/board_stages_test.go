package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fillStages adds to the ST-2 fixture a task of every running and gating stage and four more failed tasks.
func fillStages(t *testing.T, e *env) {
	t.Helper()
	fillBoard(t, e)
	step := func(fn func(ctx context.Context, tx *store.Tx) error) {
		e.tx(t, fn)
		e.clk.Advance(time.Minute)
	}
	task := func(id string, pr int, detail string, states ...model.TaskState) {
		step(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: projAlpha, Title: "title " + id,
				Shape: model.ShapePR, PR: pr}); err != nil {
				return err
			}
			for i, st := range states {
				d := ""
				if i == len(states)-1 {
					d = detail
				}
				if err := tx.SetTaskState(ctx, model.TaskID(id), st, d); err != nil {
					return err
				}
			}
			return nil
		})
	}
	run := func(id string, slot int, res *model.Result) {
		step(func(ctx context.Context, tx *store.Tx) error {
			rid := model.RunID(id + "-1")
			if err := tx.CreateRun(ctx, model.Run{ID: rid, TaskID: model.TaskID(id), Number: 1, Slot: slot,
				State: model.RunWorking, Worker: model.Worker{Host: hostNUC, Agent: string(rid)}}); err != nil {
				return err
			}
			if res == nil {
				return nil
			}
			return tx.SetRunResult(ctx, rid, *res)
		})
	}
	event := func(id string, typ model.EventType, detail string) {
		step(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: model.TaskID(id),
				Detail: detail})
			return err
		})
	}
	task("run0", 0, "", model.TaskRunning)
	task("run1", 0, "", model.TaskRunning)
	run("run1", 2, nil)
	task("run2", 9, "", model.TaskRunning)
	run("run2", 3, nil)
	task("g1", 0, "", model.TaskRunning, model.TaskGating)
	run("g1", 1, &model.Result{Kind: model.ResultDonePR, PR: 21})
	task("g2", 0, "", model.TaskRunning, model.TaskGating)
	event("g2", model.EventGateVerdict, "green #22: GREEN code fix (auto)")
	task("g3", 0, "", model.TaskRunning, model.TaskGating)
	event("g3", model.EventGateVerdict, "ready #23: GREEN docs; changes docs")
	event("g3", model.EventOwnerGo, "go #23")
	task("g4", 0, "", model.TaskRunning, model.TaskGating)
	run("g4", 4, nil)
	task("pm1", 0, "", model.TaskRunning, model.TaskGating)
	event("pm1", model.EventGateVerdict, "green #24: GREEN code fix (auto)")
	step(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, "pm1", model.TaskPostMerge, "merged #24")
	})
	for _, id := range []string{"f2", "f3", "f4", "f5"} {
		task(id, 0, "run "+id+"-1 timed out", model.TaskRunning, model.TaskFailed)
	}
}

// checkBoardGolden compares each project's section, picked from snap, with testdata/board.<name>.golden.json.
func checkBoardGolden(t *testing.T, snap wire.Snapshot, name string, pick func(wire.BoardProject) any) {
	t.Helper()
	data := map[string]any{}
	for _, b := range snap.Board {
		data[b.Project] = pick(b)
	}
	got, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got = append(got, '\n')
	golden := filepath.Join("testdata", "board."+name+".golden.json")
	if *update {
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden: %v; run go test ./internal/api -update", err)
	}
	if diff := cmp.Diff(string(want), string(got)); diff != "" {
		t.Errorf("board %s (-want +got):\n%s", name, diff)
	}
}

// The board sections named after the task state they list.
const (
	secRunning = string(model.TaskRunning)
	secGating  = string(model.TaskGating)
	secFailed  = string(model.TaskFailed)
)

// secNext is the section of the queued tasks.
const secNext = "next"

// stagesOf names every stage section of b that lists task id.
func stagesOf(b wire.BoardProject, id string) []string {
	var out []string
	has := func(name string, n int, at func(int) string) {
		for i := range n {
			if at(i) == id {
				out = append(out, name)
			}
		}
	}
	has(secNext, len(b.Next), func(i int) string { return b.Next[i].ID })
	has("waiting", len(b.Waiting), func(i int) string { return b.Waiting[i].ID })
	has("decisions", len(b.Decisions), func(i int) string { return b.Decisions[i].ID })
	has(secRunning, len(b.Running), func(i int) string { return b.Running[i].ID })
	has(secGating, len(b.Gating), func(i int) string { return b.Gating[i].ID })
	return out
}

func boardOf(t *testing.T, snap wire.Snapshot, project string) wire.BoardProject {
	t.Helper()
	for _, b := range snap.Board {
		if b.Project == project {
			return b
		}
	}
	t.Fatalf("board has no project %s", project)
	return wire.BoardProject{}
}

func gateOf(t *testing.T, b wire.BoardProject, id string) wire.BoardGate {
	t.Helper()
	for _, g := range b.Gating {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("gating has no task %s: %+v", id, b.Gating)
	return wire.BoardGate{}
}

// TestBoardStages covers the running, gating and failed sections of the board (see SCENARIOS UI-7, UI-8).
func TestBoardStages(t *testing.T) {
	t.Run("UI-7_running_and_gating_match_their_golden_files", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillStages(t, e)
		snap := snapshot(t, e)
		checkBoardGolden(t, snap, secRunning, func(b wire.BoardProject) any { return b.Running })
		checkBoardGolden(t, snap, secGating, func(b wire.BoardProject) any { return b.Gating })
	})
	t.Run("UI-8_failed_lists_the_newest_four_with_their_reason", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillStages(t, e)
		snap := snapshot(t, e)
		checkBoardGolden(t, snap, secFailed, func(b wire.BoardProject) any { return b.Failed })
		b := boardOf(t, snap, projAlpha)
		if b.Failed.Count != 5 || len(b.Failed.Newest) != 4 || b.Failed.Newest[0].ID != "f5" {
			t.Errorf("failed = %+v, want count 5 and the newest four, f5 first", b.Failed)
		}
		for _, f := range b.Failed.Newest {
			if f.Reason == "" {
				t.Errorf("failed task %s has no reason", f.ID)
			}
			if !slices.ContainsFunc(b.Waiting, func(w wire.BoardTask) bool { return w.ID == f.ID }) {
				t.Errorf("failed task %s is not under waiting", f.ID)
			}
		}
	})
	t.Run("UI-7_every_open_task_is_in_exactly_one_stage", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillStages(t, e)
		snap := snapshot(t, e)
		if len(snap.Tasks) == 0 {
			t.Fatal("the fixture has no open task")
		}
		for _, task := range snap.Tasks {
			if got := stagesOf(boardOf(t, snap, task.Project), task.ID); len(got) != 1 {
				t.Errorf("task %s (%s) is in stages %v, want exactly one", task.ID, task.State, got)
			}
		}
		b := boardOf(t, snap, projAlpha)
		for _, r := range b.Ready {
			g := gateOf(t, b, r.ID)
			if g.Stage != wire.GateStageReady || g.PR != r.PR {
				t.Errorf("ready %s is gating as %+v, want stage ready and PR %d", r.ID, g, r.PR)
			}
		}
	})
	t.Run("UI-7_a_PR_leaves_ready_with_the_recorded_go_until_a_newer_ready_verdict", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillStages(t, e)
		b := boardOf(t, snapshot(t, e), projAlpha)
		isG3 := func(r wire.BoardReady) bool { return r.ID == "g3" }
		g := gateOf(t, b, "g3")
		if slices.ContainsFunc(b.Ready, isG3) || g.Stage != wire.GateStageMerging || g.GateVerdict == nil || g.GateVerdict.Ready {
			t.Errorf("after the go: ready %+v, gate %+v, want g3 merging, not ready and not listed", b.Ready, g)
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "g3",
				Detail: "ready #23: GREEN docs"})
			return err
		})
		b = boardOf(t, snapshot(t, e), projAlpha)
		if g := gateOf(t, b, "g3"); !slices.ContainsFunc(b.Ready, isG3) || g.Stage != wire.GateStageReady {
			t.Errorf("after a newer ready verdict: ready %+v, gate %+v, want g3 listed again", b.Ready, g)
		}
	})
	t.Run("UI-7_a_blocked_queued_task_stays_in_next", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillStages(t, e)
		b := boardOf(t, snapshot(t, e), projAlpha)
		if got := stagesOf(b, "n1"); !cmp.Equal(got, []string{secNext}) {
			t.Fatalf("blocked n1 is in %v, want [next]", got)
		}
		if i := slices.IndexFunc(b.Next, func(x wire.BoardTask) bool { return x.ID == "n1" }); !b.Next[i].Blocked {
			t.Errorf("n1 = %+v, want blocked: anchor is still open", b.Next[i])
		}
	})
	t.Run("UI-7_a_task_with_a_run_but_no_PR_has_no_pr", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		fillStages(t, e)
		b := boardOf(t, snapshot(t, e), projAlpha)
		i := slices.IndexFunc(b.Running, func(r wire.BoardRun) bool { return r.ID == "run1" })
		if i < 0 {
			t.Fatalf("running has no run1: %+v", b.Running)
		}
		want := wire.BoardRun{ID: "run1", Title: "title run1", Shape: string(model.ShapePR),
			UpdatedAt: b.Running[i].UpdatedAt, RunID: "run1-1", Slot: 2, Host: hostNUC, StartedAt: b.Running[i].StartedAt}
		if diff := cmp.Diff(want, b.Running[i]); diff != "" || want.StartedAt.IsZero() {
			t.Errorf("run1 (-want +got):\n%s", diff)
		}
		if g := gateOf(t, b, "g4"); g.PR != 0 || g.Stage != wire.GateStageChecking {
			t.Errorf("g4 = %+v, want no PR and stage %s", g, wire.GateStageChecking)
		}
	})
	t.Run("UI-7_a_task_moves_stage_between_snapshots", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "x", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		})
		at := func(want string, stage string, change func(ctx context.Context, tx *store.Tx) error) {
			t.Helper()
			if change != nil {
				e.tx(t, change)
			}
			b := boardOf(t, snapshot(t, e), projAlpha)
			var wantIn []string
			if want != "" {
				wantIn = []string{want}
			}
			if got := stagesOf(b, "x"); !cmp.Equal(got, wantIn) {
				t.Fatalf("x is in %v, want %v", got, wantIn)
			}
			if stage != "" {
				if g := gateOf(t, b, "x"); g.Stage != stage {
					t.Errorf("x gate stage = %q, want %q", g.Stage, stage)
				}
			}
		}
		state := func(to model.TaskState) func(ctx context.Context, tx *store.Tx) error {
			return func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskState(ctx, "x", to, "") }
		}
		verdict := func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "x",
				Detail: "ready #5: GREEN"})
			return err
		}
		at(secNext, "", nil)
		at(secRunning, "", state(model.TaskRunning))
		at(secGating, wire.GateStageChecking, state(model.TaskGating))
		at(secGating, wire.GateStageReady, verdict)
		at(secGating, wire.GateStageMerging, state(model.TaskPostMerge))
		at("", "", state(model.TaskDone))
	})
	t.Run("UI-11_a_green_verdict_without_a_PR_number_waits_with_its_reason", func(t *testing.T) {
		e := newFleetEnv(t, nil)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "x", Project: projAlpha, Shape: model.ShapePR}); err != nil {
				return err
			}
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, "x", st, ""); err != nil {
					return err
				}
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "x",
				Detail: "green #abc: GREEN"})
			return err
		})
		b := boardOf(t, snapshot(t, e), projAlpha)
		if len(b.Waiting) != 1 || b.Waiting[0].ID != "x" || !strings.HasPrefix(b.Waiting[0].Reason, unparsedReason) {
			t.Errorf("waiting = %+v, want x with an unparsed reason", b.Waiting)
		}
		if len(b.Gating) != 0 || len(b.Ready) != 0 {
			t.Errorf("gating = %+v, ready = %+v, want none: an unreadable verdict is never a PR", b.Gating, b.Ready)
		}
	})
}
