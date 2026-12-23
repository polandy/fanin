package sched

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// livenessQueries is how many queries one liveness read of project alpha runs with n queued tasks.
func livenessQueries(t *testing.T, n int) int64 {
	h := newHarness(t, testConfig())
	h.start()
	for i := range n {
		h.addTask(model.Task{ID: model.TaskID(fmt.Sprintf("q%d", i)), Title: fmt.Sprintf("queued %d", i)})
	}
	h.quiet()
	var got int64
	h.onLoop(func(ctx context.Context) {
		before := h.st.Queries()
		if _, _, err := h.s.livenessInput(ctx, h.alpha()); err != nil {
			t.Errorf("livenessInput = %v, want nil", err)
		}
		got = h.st.Queries() - before
	})
	return got
}

// see SCENARIOS SQ-36
func TestLivenessReadsProjectOnce(t *testing.T) {
	t.Run("SQ-36_a_liveness_read_runs_the_same_queries_whatever_the_task_count", func(t *testing.T) {
		few, many := livenessQueries(t, 2), livenessQueries(t, 12)
		if few != many {
			t.Errorf("queries with 2 queued tasks = %d, with 12 = %d, want the same: read the tasks and runs once, not per task", few, many)
		}
	})
}

// The task reads a step makes at most once per store state, each named by a part of its query.
const (
	readTasks   = "FROM tasks WHERE project = ?\n\t\tORDER BY created_at, id"
	readRuns    = "FROM runs WHERE task_id IN ("
	readEnded   = "SELECT r.slot, r.state, t.state FROM runs r"
	readStarts  = "WHERE start_now = 1"
	readTickLen = 24 * time.Hour
)

// stepReads are the reads of the kept kind; a rig counts them and fails the one named by broken.
var stepReads = []string{readTasks, readRuns, readEnded, readStarts}

var errStepRead = errors.New("injected task read fault")

// readRig is a scheduler over projects that a stop hold keeps idle, with its task reads counted.
type readRig struct {
	*harness
	mu     sync.Mutex
	reads  map[string]int
	broken string
	ticks  int
}

// queuedIn is a pr task of the owner in project.
func queuedIn(id model.TaskID, project string) model.Task {
	task := inProject(ownerTask(id), project)
	task.Shape = model.ShapePR
	return task
}

// newReadRig starts n projects with an open and a start now lane task under a stop hold and tasks-2 ended ones each.
func newReadRig(t *testing.T, n, tasks int) *readRig {
	t.Helper()
	cfg := testConfig()
	base := cfg.Projects[0]
	base.LoopStallAfter = config.Duration(time.Hour)
	cfg.Projects = nil
	for i := range n {
		p := base
		if i > 0 {
			p.Name, p.Path = fmt.Sprintf("%s%d", base.Name, i), fmt.Sprintf("%s%d", base.Path, i)
		}
		cfg.Projects = append(cfg.Projects, p)
	}
	r := &readRig{harness: newHarness(t, cfg), reads: map[string]int{}}
	r.storeOpts = []store.Option{store.WithReadHook(r.onRead), store.WithPageCount()}
	r.reopen()
	r.questions = r.ownerService()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, p := range cfg.Projects {
			if _, err := tx.SetHold(ctx, model.Hold{Project: p.Name, Kind: model.HoldStop, Reason: "idle fixture"}); err != nil {
				return err
			}
			for i := range tasks {
				task := queuedIn(model.TaskID(fmt.Sprintf("%s-t%d", p.Name, i)), p.Name)
				task.FixLane = i == 1
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			if err := tx.SetTaskStartNow(ctx, model.TaskID(p.Name+"-t1")); err != nil {
				return err
			}
		}
		return nil
	})
	r.sql(`UPDATE tasks SET state = 'done' WHERE id NOT LIKE '%-t0' AND id NOT LIKE '%-t1'`)
	r.start()
	r.quiet()
	r.noBackground()
	return r
}

func (r *readRig) onRead(query string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, part := range stepReads {
		if !strings.Contains(query, part) {
			continue
		}
		r.reads[part]++
		if r.broken == part {
			return errStepRead
		}
	}
	return nil
}

// fail makes every read of kind part fail, none when it is empty.
func (r *readRig) fail(part string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.broken = part
}

// counted returns the task reads fn makes.
func (r *readRig) counted(fn func()) map[string]int {
	r.mu.Lock()
	clear(r.reads)
	r.mu.Unlock()
	fn()
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.reads)
}

// write commits fn from the loop.
func (r *readRig) write(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) {
	if err := r.st.Transition(ctx, fn); err != nil {
		r.t.Errorf("write between two phases: %v", err)
	}
}

// tick commits a write that adds no event, so whatever was read before it is stale.
func (r *readRig) tick(ctx context.Context) {
	r.ticks++
	r.write(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, Kind: intake.CronTimerPrefix + "tick",
			DueAt: epoch.Add(time.Duration(r.ticks) * readTickLen)})
		return err
	})
}

// see SCENARIOS SQ-52
func TestStepReadsTasksOnce(t *testing.T) {
	for _, tc := range []struct{ projects, tasks int }{{2, 10}, {6, 10}, {2, 500}} {
		t.Run(fmt.Sprintf("SQ-52_a_step_reads_%d_projects_of_%d_tasks_once", tc.projects, tc.tasks), func(t *testing.T) {
			r := newReadRig(t, tc.projects, tc.tasks)
			want := map[string]int{readTasks: tc.projects, readRuns: tc.projects, readEnded: tc.projects, readStarts: 1}
			r.onLoop(func(ctx context.Context) {
				r.tick(ctx)
				writes, queries, pages := r.st.WriteCount(), r.st.Queries(), r.st.PageReads()
				got := r.counted(func() { r.s.step(ctx) })
				t.Logf("one idle step: %d queries, %d pages", r.st.Queries()-queries, r.st.PageReads()-pages)
				if n := r.st.WriteCount() - writes; n != 0 {
					t.Errorf("the idle step counted %d writes, want 0", n)
				}
				if diff := cmp.Diff(want, got); diff != "" {
					t.Errorf("task reads of a step (-want +got):\n%s", diff)
				}
				if got := r.counted(func() { r.s.step(ctx) }); len(got) != 0 {
					t.Errorf("task reads of a second step on the same store = %v, want none", got)
				}
			})
		})
	}
	t.Run("SQ-52_every_pick_shares_the_read_of_the_step", func(t *testing.T) {
		r := newReadRig(t, 1, 10)
		r.onLoop(func(ctx context.Context) {
			r.tick(ctx)
			got := r.counted(func() {
				for name, pick := range map[string]func(context.Context, config.Project) (model.Task, bool, error){
					"nextTask": r.s.nextTask, "fixLaneTask": r.s.fixLaneTask, "holdFixTask": r.s.holdFixTask, "startNowTask": r.s.startNowTask,
				} {
					if task, ok, err := pick(ctx, r.alpha()); err != nil || ok {
						t.Errorf("%s = %s, %v, %v; want no task past the stop hold", name, task.ID, ok, err)
					}
				}
			})
			if diff := cmp.Diff(map[string]int{readTasks: 1, readRuns: 1, readStarts: 1}, got); diff != "" {
				t.Errorf("task reads of the picks (-want +got):\n%s", diff)
			}
		})
	})
	t.Run("SQ-52_open_prs_read_off_the_loop_leave_the_kept_view_alone", func(t *testing.T) {
		r := newReadRig(t, 1, 10)
		var p config.Project
		r.onLoop(func(ctx context.Context) {
			p = r.alpha()
			if _, err := r.s.view(ctx, p); err != nil {
				t.Errorf("view = %v, want nil", err)
			}
		})
		got := r.counted(func() {
			if _, err := r.s.openPRs(t.Context(), p); err != nil {
				t.Errorf("openPRs = %v, want nil", err)
			}
		})
		if got[readTasks] != 1 {
			t.Errorf("openPRs off the loop read the tasks %d times, want its own read", got[readTasks])
		}
	})
}

// see SCENARIOS SQ-52
func TestStepReadsAreFresh(t *testing.T) {
	t.Run("SQ-52_a_task_created_between_two_phases_is_in_the_next_view", func(t *testing.T) {
		r := newReadRig(t, 2, 10)
		r.onLoop(func(ctx context.Context) {
			if err := r.s.dispatch(ctx); err != nil {
				t.Errorf("dispatch = %v, want nil", err)
			}
			r.write(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateTask(ctx, queuedIn("fresh", projAlpha))
			})
			got := r.counted(func() {
				in, _, err := r.s.livenessInput(ctx, r.alpha())
				isFresh := func(task model.Task) bool { return task.ID == "fresh" }
				if err != nil || !slices.ContainsFunc(in.Tasks, isFresh) || !slices.ContainsFunc(in.Ready, isFresh) {
					t.Errorf("liveness input after the write has tasks %d, ready %d, err %v; want task fresh in both",
						len(in.Tasks), len(in.Ready), err)
				}
			})
			if got[readTasks] != 1 {
				t.Errorf("the reader after the write read the tasks %d times, want 1", got[readTasks])
			}
		})
	})
	t.Run("SQ-52_a_start_now_mark_between_two_reads_is_seen", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.onLoop(func(ctx context.Context) {
			if _, ok, err := h.s.startNowTask(ctx, h.alpha()); err != nil || ok {
				t.Errorf("startNowTask = %v, %v; want none yet", ok, err)
			}
			if err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				lane := queuedIn("n1", projAlpha)
				lane.FixLane = true
				if err := tx.CreateTask(ctx, lane); err != nil {
					return err
				}
				return tx.SetTaskStartNow(ctx, "n1")
			}); err != nil {
				t.Error(err)
			}
			if task, ok, err := h.s.startNowTask(ctx, h.alpha()); err != nil || !ok || task.ID != "n1" {
				t.Errorf("startNowTask after the mark = %q, %v, %v; want n1", task.ID, ok, err)
			}
		})
	})
	t.Run("SQ-52_a_slot_an_ended_task_takes_between_two_reads_is_seen", func(t *testing.T) {
		r := newReadRig(t, 1, 10)
		r.onLoop(func(ctx context.Context) {
			before, err := r.s.load(ctx, r.alpha())
			if err != nil || before.used[2] {
				t.Errorf("load = %+v, %v; want slot 2 free", before, err)
			}
			id := model.TaskID(projAlpha + "-t5")
			r.write(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, Slot: 2, Token: "t"})
			})
			after, err := r.s.load(ctx, r.alpha())
			if err != nil || !after.used[2] {
				t.Errorf("load after the write = %+v, %v; want slot 2 held by the ended task's run", after, err)
			}
			r.write(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunState(ctx, RunID(id, 1), model.RunCanceled, "test over")
			})
		})
	})
}

// see SCENARIOS SQ-52
func TestUnreadableStepReadKeepsNothing(t *testing.T) {
	for name, part := range map[string]string{"tasks": readTasks, "runs": readRuns, "ended_slots": readEnded, "start_now": readStarts} {
		t.Run("SQ-52_unreadable_"+name+"_fail_the_step_and_the_retry_reads_again", func(t *testing.T) {
			r := newReadRig(t, 1, 10)
			r.onLoop(func(ctx context.Context) {
				r.tick(ctx)
				r.fail(part)
				failed := r.counted(func() { r.s.step(ctx) })
				r.fail("")
				if failed[part] == 0 || !r.s.errHeld(projAlpha) {
					t.Errorf("step with an unreadable read: %d reads, project held = %v; want it read and held",
						failed[part], r.s.errHeld(projAlpha))
				}
				if !strings.Contains(r.logs.String(), errStepRead.Error()) {
					t.Errorf("log lacks %q", errStepRead)
				}
				delete(r.s.errHold, projAlpha)
				got := r.counted(func() { r.s.step(ctx) })
				if got[part] != 1 || r.s.errHeld(projAlpha) {
					t.Errorf("the retry made %d reads, project held = %v; want one read and no hold", got[part], r.s.errHeld(projAlpha))
				}
			})
		})
	}
}
