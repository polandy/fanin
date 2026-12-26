package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	swWipA1 = "wip/a1"
	swWipA2 = "wip/a2"
	swWipM1 = "wip/m1"
)

// fakeWipForge is a forge with the wip branches heads; open are the heads of open PRs, gone the branches it lacks.
type fakeWipForge struct {
	mu      sync.Mutex
	heads   []string
	open    []string
	gone    map[string]bool
	err     error
	headErr error
	openErr error
	deleted []string
	// tries counts the DeleteBranch calls.
	tries int
	// openReads counts the OpenHeads calls.
	openReads int
}

func (f *fakeWipForge) WipHeads(context.Context, config.Project) ([]string, error) {
	offLoop("WipBranches.WipHeads")
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.heads), f.headErr
}

func (f *fakeWipForge) OpenHeads(context.Context, config.Project) ([]string, error) {
	offLoop("WipBranches.OpenHeads")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openReads++
	return slices.Clone(f.open), f.openErr
}

func (f *fakeWipForge) DeleteBranch(_ context.Context, _ config.Project, branch string) error {
	offLoop("WipBranches.DeleteBranch")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tries++
	if f.err != nil {
		return f.err
	}
	f.heads = slices.DeleteFunc(f.heads, func(h string) bool { return h == branch })
	if f.gone[branch] {
		return forge.ErrNotFound
	}
	f.deleted = append(f.deleted, branch)
	return nil
}

func (f *fakeWipForge) deletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.deleted)
}

func (f *fakeWipForge) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.openReads
}

func (f *fakeWipForge) set(change func(*fakeWipForge)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

// wipRun adds a run of task id in state.
func (h *harness) wipRun(id model.TaskID, state model.RunState) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, State: state, Token: "t"})
	})
}

func TestSweepWipBranch(t *testing.T) {
	parallel(t)
	// marker is a done task whose branch the sweep always deletes: the positive signal beside an absence.
	newWip := func(t *testing.T, heads ...string) (*harness, *fakeWipForge) {
		h := newHarness(t, testConfig())
		f := &fakeWipForge{heads: append(heads, swWipM1)}
		h.wipForge = f
		h.addTask(model.Task{ID: "m1", State: model.TaskDone})
		return h, f
	}
	// passed waits until the off-loop pass posted its answers.
	passed := func(h *harness) { h.onLoopUntil(func() bool { return len(h.s.wipBusy) == 0 }) }
	start := func(h *harness) {
		h.start()
		passed(h)
	}
	pass := func(h *harness) {
		h.reapPass()
		passed(h)
	}
	wantDeleted := func(t *testing.T, f *fakeWipForge, want ...string) {
		t.Helper()
		got := f.deletes()
		slices.Sort(got)
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("deleted (-want +got):\n%s", diff)
		}
	}

	t.Run("SW-21_a_canceled_task_loses_its_wip_branch_and_one_event_names_it", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.wipRun("a1", model.RunCanceled)
		start(h)
		pass(h)
		wantDeleted(t, f, swWipA1, swWipM1)
		if ev := h.events("a1", model.EventWipBranchDeleted); len(ev) != 1 {
			t.Errorf("wip_branch_deleted events = %q, want one", ev)
		}
	})

	for _, state := range []model.TaskState{model.TaskFailed, model.TaskCanceled} {
		t.Run("SW-21_a_superseded_"+string(state)+"_task_loses_its_branch_and_the_replacement_keeps_its_own", func(t *testing.T) {
			h, f := newWip(t, swWipA1, swWipA2)
			h.addTask(model.Task{ID: "a1", State: model.TaskFailed})
			h.addTask(model.Task{ID: "a2", State: model.TaskQueued})
			h.sql(`UPDATE tasks SET state = '` + string(state) + `', superseded_by = 'a2' WHERE id = 'a1'`)
			start(h)
			wantDeleted(t, f, swWipA1, swWipM1)
		})
	}

	t.Run("SW-21_a_failed_task_with_no_resume_pending_loses_its_branch", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		h.addTask(model.Task{ID: "a1", State: model.TaskFailed})
		start(h)
		wantDeleted(t, f, swWipA1, swWipM1)
	})

	t.Run("SW-21_a_failed_task_that_resumes_by_itself_keeps_it", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		h.addTask(model.Task{ID: "a1", State: model.TaskFailed})
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: h.cfg.Projects[0].Name, TaskID: "a1", Kind: TimerAutoResume,
				DueAt: h.clk.Now().Add(AutoResumeAfter)})
			return err
		})
		start(h)
		wantDeleted(t, f, swWipM1)
	})

	for _, state := range []model.TaskState{model.TaskPaused, model.TaskNeedsOwner} {
		t.Run("SW-21_a_"+string(state)+"_task_keeps_its_branch", func(t *testing.T) {
			h, f := newWip(t, swWipA1)
			h.addTask(model.Task{ID: "a1", State: state})
			start(h)
			wantDeleted(t, f, swWipM1)
		})
	}

	t.Run("SW-21_a_branch_of_no_known_task_stays_and_is_logged_once", func(t *testing.T) {
		h, f := newWip(t, "wip/zz9")
		start(h)
		pass(h)
		pass(h)
		wantDeleted(t, f, swWipM1)
		if n := strings.Count(h.logs.String(), "no task for this branch"); n != 1 {
			t.Errorf("unknown branch log lines = %d, want 1", n)
		}
	})

	t.Run("SW-21_a_branch_an_open_task_continues_stays", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.addTask(model.Task{ID: "a2", State: model.TaskPaused, Branch: swWipA1})
		start(h)
		wantDeleted(t, f, swWipM1)
	})

	t.Run("SW-21_an_open_pr_on_the_branch_keeps_it", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		f.open = []string{swWipA1}
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		start(h)
		pass(h)
		wantDeleted(t, f, swWipM1)
		if ev := h.events("a1", model.EventWipBranchDeleted); len(ev) != 0 {
			t.Errorf("wip_branch_deleted events = %q, want none", ev)
		}
	})

	t.Run("SW-21_a_live_run_keeps_the_branch", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		h.addTask(model.Task{ID: "a1", State: model.TaskCanceled})
		h.wipRun("a1", model.RunWorking)
		start(h)
		wantDeleted(t, f, swWipM1)
	})

	for name, fail := range map[string]func(*fakeWipForge, error){
		"branch": func(f *fakeWipForge, err error) { f.headErr = err },
		"PR":     func(f *fakeWipForge, err error) { f.openErr = err },
	} {
		t.Run("SW-21_an_unreadable_"+name+"_list_deletes_nothing_and_the_next_pass_retries", func(t *testing.T) {
			h, f := newWip(t)
			fail(f, errors.New("503"))
			start(h)
			wantDeleted(t, f)
			f.set(func(f *fakeWipForge) { fail(f, nil) })
			pass(h)
			wantDeleted(t, f, swWipM1)
		})
	}

	t.Run("SW-27_a_failing_delete_is_tried_with_a_growing_pause_and_logged_once", func(t *testing.T) {
		h, f := newWip(t)
		f.err = errors.New("503")
		start(h)
		tries := func() (n int) { f.set(func(f *fakeWipForge) { n = f.tries }); return n }
		if n := tries(); n != 1 {
			t.Fatalf("tries of the first pass = %d, want 1", n)
		}
		if diff := cmp.Diff([]int{1, 3, 7, 15}, h.minutesTried(20, tries)); diff != "" {
			t.Errorf("passes that tried (-want +got):\n%s", diff)
		}
		if n := strings.Count(h.logs.String(), "the forge kept the branch"); n != 1 {
			t.Errorf("log lines of one unchanged failure = %d, want 1", n)
		}
	})

	t.Run("SW-21_a_failed_delete_is_one_event_and_the_next_pass_retries", func(t *testing.T) {
		h, f := newWip(t)
		f.err = errors.New("503")
		start(h)
		pass(h)
		pass(h)
		if kept := h.events("m1", model.EventResourceKept); len(kept) != 1 {
			t.Errorf("resource_kept events = %q, want one for the repeated error", kept)
		}
		if ev := h.events("m1", model.EventWipBranchDeleted); len(ev) != 0 {
			t.Errorf("wip_branch_deleted events = %q, want none while the forge fails", ev)
		}
		if !strings.Contains(h.logs.String(), "task_id=m1") {
			t.Error("the failed delete is not logged with task_id")
		}
		f.set(func(f *fakeWipForge) { f.err = nil })
		pass(h)
		wantDeleted(t, f, swWipM1)
		if ev := h.events("m1", model.EventWipBranchDeleted); len(ev) != 1 {
			t.Errorf("wip_branch_deleted events = %q, want one", ev)
		}
	})

	t.Run("SW-21_a_branch_already_gone_records_nothing", func(t *testing.T) {
		h, f := newWip(t)
		f.gone = map[string]bool{swWipM1: true}
		start(h)
		for _, typ := range []model.EventType{model.EventWipBranchDeleted, model.EventResourceKept} {
			if ev := h.events("m1", typ); len(ev) != 0 {
				t.Errorf("%s events = %q, want none", typ, ev)
			}
		}
		if got := f.heads; len(got) != 0 {
			t.Errorf("heads = %v, want the delete tried", got)
		}
	})

	t.Run("SW-21_the_branch_stays_while_its_salvage_push_runs", func(t *testing.T) {
		r, run := replaceRig(t, widenConfig(), plainFiles, nil)
		begin, release := r.bw.holdSalvage()
		if err := r.questions.(*owner.Service).Cancel(t.Context(), run.TaskID, "", whyReplace); err != nil {
			t.Fatal(err)
		}
		r.quiet()
		r.untilOff(func() bool { return r.s.background.Load() == 1 }) // only the held push is left
		r.quiet()
		r.untilOff(func() bool {
			defer begin() // after a first check: the held push wakes no loop step
			return len(r.bw.salvaged()) == 1
		})
		f := &fakeWipForge{heads: []string{swWipA1, swWipM1}}
		r.onLoop(func(context.Context) { r.s.d.WipBranches = f })
		r.addTask(model.Task{ID: "m1", State: model.TaskDone})
		pass(r.harness)
		wantDeleted(t, f, swWipM1)
		release()
		r.until(r.logged(SalvagedLog))
		pass(r.harness)
		wantDeleted(t, f, swWipA1, swWipM1)
	})

	t.Run("SW-21_one_pass_tries_at_most_ReapPerPass_branches", func(t *testing.T) {
		h, f := newWip(t)
		for i := range ReapPerPass + 1 {
			id := model.TaskID(fmt.Sprintf("c%02d", i))
			h.addTask(model.Task{ID: id, State: model.TaskCanceled})
			f.heads = append(f.heads, WipBranchPrefix+string(id))
		}
		start(h)
		if got := len(f.deletes()); got != ReapPerPass {
			t.Errorf("deletes of the first pass = %d, want %d", got, ReapPerPass)
		}
		pass(h)
		if got := len(f.deletes()); got != ReapPerPass+2 {
			t.Errorf("deletes after the second pass = %d, want %d", got, ReapPerPass+2)
		}
	})

	t.Run("SW-21_no_due_branch_reads_no_open_pr_list", func(t *testing.T) {
		h, f := newWip(t, swWipA1)
		f.heads = []string{swWipA1}
		h.addTask(model.Task{ID: "a1", State: model.TaskPaused})
		start(h)
		wantDeleted(t, f)
		if got := f.reads(); got != 0 {
			t.Errorf("open PR reads with no due branch = %d, want 0", got)
		}
		f.set(func(f *fakeWipForge) { f.heads = append(f.heads, swWipM1) })
		pass(h)
		wantDeleted(t, f, swWipM1)
		if got := f.reads(); got != 1 {
			t.Errorf("open PR reads with one due branch = %d, want 1", got)
		}
	})

	t.Run("SW-21_open_pr_branches_do_not_use_up_the_pass", func(t *testing.T) {
		h, f := newWip(t)
		f.heads = nil
		for i := range ReapPerPass {
			id := model.TaskID(fmt.Sprintf("c%02d", i))
			h.addTask(model.Task{ID: id, State: model.TaskCanceled})
			f.heads = append(f.heads, WipBranchPrefix+string(id))
		}
		f.open = slices.Clone(f.heads)
		f.heads = append(f.heads, swWipM1) // last, so a limit applied first would cut it
		start(h)
		wantDeleted(t, f, swWipM1)
	})
}
