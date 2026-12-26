package sched

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/runtmp"
	"github.com/polandy/fanin/internal/store"
)

const tempRoot = "/srv/tmp/fanin-run-1000/"

var errTempDisk = errors.New("disk quota exceeded")

// fakeTemp keeps the run directories in memory and records each removal it was asked for.
type fakeTemp struct {
	mu                         sync.Mutex
	dirs                       map[model.RunID]bool
	odd                        []runtmp.Entry
	removed                    []model.RunID
	lists                      int
	makeErr, listErr, checkErr error
}

func newFakeTemp(dirs ...model.RunID) *fakeTemp {
	f := &fakeTemp{dirs: map[model.RunID]bool{}}
	for _, d := range dirs {
		f.dirs[d] = true
	}
	return f
}

func (f *fakeTemp) Make(_ context.Context, _ string, run model.RunID, sub string) (string, error) {
	offLoop("RunTemp.Make")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.makeErr != nil {
		return "", f.makeErr
	}
	f.dirs[run] = true
	return tempRoot + string(run) + sub, nil
}

func (f *fakeTemp) List(context.Context, string) ([]runtmp.Entry, error) {
	offLoop("RunTemp.List")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := slices.Clone(f.odd)
	for d := range f.dirs {
		out = append(out, runtmp.Entry{Name: string(d), Path: tempRoot + string(d)})
	}
	slices.SortFunc(out, func(a, b runtmp.Entry) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

func (f *fakeTemp) Remove(_ context.Context, _ string, run model.RunID) error {
	offLoop("RunTemp.Remove")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, run)
	if f.checkErr != nil {
		return f.checkErr
	}
	delete(f.dirs, run)
	return nil
}

func (f *fakeTemp) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// wantRemoved compares the removals asked for so far, in order.
func (f *fakeTemp) wantRemoved(t *testing.T, want ...model.RunID) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if diff := gocmp.Diff(want, f.removed); diff != "" {
		t.Errorf("removals (-want +got):\n%s", diff)
	}
}

func tempHarness(t *testing.T, f *fakeTemp) *harness {
	t.Helper()
	h := newHarness(t, testConfig())
	h.temp = f
	h.start()
	h.noBackground()
	return h
}

// tempPass moves the clock by d, once every worker close in flight is recorded, and waits for the reconcile pass
// there and the removals it started.
func (h *harness) tempPass(d time.Duration) {
	h.t.Helper()
	h.noBackground()
	h.advance(d)
	h.noBackground()
}

// see SCENARIOS SP-39
func TestRunTempAtStart(t *testing.T) {
	parallel(t)
	t.Run("SP-39_a_worker_starts_with_its_own_directory", func(t *testing.T) {
		h := tempHarness(t, newFakeTemp())
		run := h.startOwner("a1")
		if got, want := h.startSpec(run.Worker.Agent).TempDir, tempRoot+string(run.ID); got != want {
			t.Errorf("TempDir = %q, want %q", got, want)
		}
	})

	t.Run("SP-39_a_directory_that_cannot_be_made_stops_the_start_with_its_path", func(t *testing.T) {
		f := newFakeTemp()
		f.makeErr = &pathError{tempRoot + string(RunID("a1", 1))}
		h := tempHarness(t, f)
		h.addTask(ownerTask("a1"))
		h.until(h.taskIn("a1", model.TaskFailed))
		if got := h.rt.starts(); len(got) != 0 {
			t.Errorf("starts = %v, want none", got)
		}
		if !strings.Contains(h.logs.String(), tempRoot+string(RunID("a1", 1))) {
			t.Error("the failed start does not name the directory")
		}
	})

	t.Run("SP-39_an_opencode_worker_of_another_user_gets_none", func(t *testing.T) {
		f := newFakeTemp()
		s := &Scheduler{d: Deps{Temp: f}}
		dir, err := s.makeTemp(t.Context(), config.Project{}, runtime.RunSpec{RunID: RunID("a1", 1), Kind: runtime.KindOpencode})
		if err != nil || dir != "" || len(f.dirs) != 0 {
			t.Errorf("makeTemp = %q, %v with %v made; want none", dir, err, f.dirs)
		}
	})
}

type pathError struct{ path string }

func (e *pathError) Error() string { return "make " + e.path + ": disk quota exceeded" }

// see SCENARIOS SW-22
func TestEndedRunTempIsRemoved(t *testing.T) {
	parallel(t)
	t.Run("SW-22_the_directory_of_an_ended_run_goes_and_the_one_of_a_live_run_stays", func(t *testing.T) {
		f := newFakeTemp()
		h := tempHarness(t, f)
		live, over := h.startOwner("a1"), h.startOwner("a2")
		h.tempPass(ReconcileEvery)
		f.wantRemoved(t)
		h.cancelled(over)
		h.tempPass(ReconcileEvery)
		f.wantRemoved(t, over.ID)
		if !f.dirs[live.ID] || f.dirs[over.ID] {
			t.Errorf("directories = %v, want only %s", f.dirs, live.ID)
		}
	})

	t.Run("SW-22_a_paused_run_keeps_it_until_a_new_run_replaces_it", func(t *testing.T) {
		f := newFakeTemp()
		h := tempHarness(t, f)
		paused, over := h.startOwner("a1"), h.startOwner("a2")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, paused.ID, model.RunTimedOut, "spent"); err != nil {
				return err
			}
			return tx.SetTaskStateCause(ctx, "a1", model.TaskPaused, model.StopTransient, "forge unreachable")
		})
		h.cancelled(over)
		h.tempPass(ReconcileEvery)
		h.tempPass(ReconcileEvery)
		f.wantRemoved(t, over.ID)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskQueued, "resumed")
		})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.tempPass(ReconcileEvery)
		f.wantRemoved(t, over.ID, paused.ID)
		if !f.dirs[RunID("a1", 2)] {
			t.Error("the new run lost its directory")
		}
	})

	t.Run("SW-22_a_worker_not_closed_yet_and_a_running_review_keep_it", func(t *testing.T) {
		f := newFakeTemp()
		h := tempHarness(t, f)
		run := h.startOwner("a1")
		h.cancelled(run)
		var closed, unclosed, reviewed bool
		h.noBackground()
		h.onLoop(func(ctx context.Context) {
			due := func(live map[model.RunID]bool) bool {
				ok, err := h.s.tempDue(ctx, run.ID, live, map[model.TaskID]reapTask{})
				if err != nil {
					t.Error(err)
				}
				return ok
			}
			closed, unclosed = due(nil), due(map[model.RunID]bool{run.ID: true})
			l, err := h.st.TakeLease(ctx, store.LeaseRequest{Project: projAlpha, TaskID: "a1", Kind: model.LeaseReview,
				Term: LeaseSlack})
			if err != nil {
				t.Error(err)
			}
			reviewed = due(nil)
			if _, err := h.st.EndLease(ctx, l); err != nil {
				t.Error(err)
			}
		})
		if !closed || unclosed || reviewed {
			t.Errorf("due closed=%v unclosed=%v reviewed=%v, want true, false, false", closed, unclosed, reviewed)
		}
	})

	t.Run("SW-22_a_failed_removal_is_logged_leaves_the_task_and_the_next_sweep_succeeds", func(t *testing.T) {
		f := newFakeTemp()
		f.checkErr = errTempDisk
		h := tempHarness(t, f)
		run := h.startOwner("a1")
		h.cancelled(run)
		h.tempPass(ReconcileEvery)
		h.tempPass(ReconcileEvery)
		f.wantRemoved(t, run.ID)
		if !h.logged(tempRemoveFailed)() || !h.logged(errTempDisk.Error())() {
			t.Errorf("the failed removal is not logged:\n%s", h.logs.String())
		}
		if got := h.task("a1").State; got != model.TaskCanceled {
			t.Errorf("task = %s, want %s", got, model.TaskCanceled)
		}
		f.set(func() { f.checkErr = nil })
		h.tempPass(TempSweepEvery)
		f.wantRemoved(t, run.ID, run.ID)
		if len(f.dirs) != 0 {
			t.Errorf("directories = %v, want none", f.dirs)
		}
	})
}

// see SCENARIOS SW-23
func TestRunTempSweep(t *testing.T) {
	parallel(t)
	t.Run("SW-23_the_start_sweep_removes_unknown_and_ended_runs_and_keeps_a_live_one", func(t *testing.T) {
		f := newFakeTemp()
		h := tempHarness(t, f)
		live, over := h.startOwner("a1"), h.startOwner("a2")
		h.cancelled(over)
		h.stop()
		f.set(func() { f.dirs["gone-9-run-1"], f.dirs[over.ID], f.removed = true, true, nil })
		h.start()
		h.noBackground()
		f.wantRemoved(t, over.ID, "gone-9-run-1")
		if !f.dirs[live.ID] || len(f.dirs) != 1 {
			t.Errorf("directories = %v, want only %s", f.dirs, live.ID)
		}
		h.cancelled(live)
		h.tempPass(ReconcileEvery)
		f.wantRemoved(t, over.ID, "gone-9-run-1", live.ID)
	})

	t.Run("SW-23_the_sweep_runs_once_a_day_and_logs_what_it_leaves_alone_once", func(t *testing.T) {
		f := newFakeTemp()
		f.odd = []runtmp.Entry{{Name: "b-run-1", Path: tempRoot + "b-run-1", Odd: "a symlink"}}
		h := tempHarness(t, f)
		h.tempPass(ReconcileEvery)
		if f.lists != 1 {
			t.Errorf("lists after a pass = %d, want 1", f.lists)
		}
		h.tempPass(TempSweepEvery)
		if f.lists != 2 {
			t.Errorf("lists after a day = %d, want 2", f.lists)
		}
		f.wantRemoved(t)
		if n := strings.Count(h.logs.String(), tempLeftAlone); n != 1 {
			t.Errorf("left alone logged %d times, want once", n)
		}
		if !h.logged(tempRoot + "b-run-1")() {
			t.Error("the entry left alone is not named")
		}
	})

	t.Run("SW-23_an_unreadable_root_is_logged_and_read_again_the_next_day", func(t *testing.T) {
		f := newFakeTemp("gone-9-run-1")
		f.listErr = errTempDisk
		h := tempHarness(t, f)
		f.wantRemoved(t)
		if !h.logged(tempListFailed)() {
			t.Error("the failed listing is not logged")
		}
		f.set(func() { f.listErr = nil })
		h.tempPass(TempSweepEvery)
		f.wantRemoved(t, "gone-9-run-1")
	})

	t.Run("SW-23_an_unreadable_store_or_run_directory_removes_nothing", func(t *testing.T) {
		f := newFakeTemp()
		h := tempHarness(t, f)
		run := h.startOwner("a1")
		h.cancelled(run)
		h.noBackground()
		restore := h.renamed("runs")
		h.onLoop(func(ctx context.Context) { h.s.removeEndedTemp(ctx) })
		restore()
		if !h.logged(tempUndecided)() {
			t.Error("the unreadable store is not logged")
		}
		f.wantRemoved(t)
	})

	t.Run("SW-23_a_drain_starts_no_removal", func(t *testing.T) {
		f := newFakeTemp("gone-9-run-1")
		h := newHarness(t, testConfig())
		h.temp, h.drainSw = f, drain.New()
		h.drainSw.Start()
		h.start()
		h.noBackground()
		f.wantRemoved(t)
		if f.lists != 0 {
			t.Errorf("lists = %d, want none", f.lists)
		}
	})
}
