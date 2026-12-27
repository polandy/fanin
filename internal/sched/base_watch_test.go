package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// watchRig is a merge rig whose base watch reads base and whose project is set up by cfg.
func watchRig(t *testing.T, base *fakeBaseCI, cfg func(*config.Config)) *mergeRig {
	t.Helper()
	c := mergeConfig()
	if cfg != nil {
		cfg(&c)
	}
	r := newMergeRig(t, c)
	r.baseCI = base
	return r
}

// tick moves the clock one base watch period and waits until the watch ended n times in all.
func (r *mergeRig) tick(n int) {
	r.t.Helper()
	r.advance(BaseWatchEvery)
	r.until(r.loggedN(BaseWatchDoneLog, n))
}

func unsettledBase() forge.BranchHead {
	return forge.BranchHead{SHA: redSHA, Checks: []forge.Check{{Name: checkBuild, State: forge.CheckPending}}}
}

func TestBaseWatchOpensCIHold(t *testing.T) {
	parallel(t)
	t.Run("MG-24_a_red_base_head_opens_one_ci_hold_and_a_second_tick_opens_no_second", func(t *testing.T) {
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
		r.start()
		r.tick(1)
		r.until(func() bool { return len(r.holds()) == 1 })
		h := r.holds()[0]
		if h.Kind != model.HoldCI || h.BaseSHA != redSHA || h.FixTask == "" {
			t.Fatalf("hold = %+v, want a ci hold on %s with a fix task", h, redSHA)
		}
		r.advance(BaseWatchEvery)
		r.until(r.loggedN(BaseWatchHeldLog, 1))
		if n := r.ciHoldsSet(); n != 1 {
			t.Errorf("hold_set events = %d, want 1", n)
		}
		if got := r.taskIDs(); !slices.Equal(got, []model.TaskID{h.FixTask}) {
			t.Errorf("open tasks = %v, want only the hold's fix task %s", got, h.FixTask)
		}
	})

	t.Run("MG-24_an_existing_fix_task_is_adopted_and_the_watch_queues_no_task", func(t *testing.T) {
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
		fix := ownerTask("f1")
		fix.Title = CIFixTitle + baseMain
		r.addTask(fix)
		r.start()
		before := r.taskIDs()
		r.tick(1)
		r.until(func() bool { return len(r.holds()) == 1 })
		if got := r.holds()[0].FixTask; got != "f1" {
			t.Errorf("fix task = %s, want the adopted f1", got)
		}
		if got := r.taskIDs(); !slices.Equal(got, before) {
			t.Errorf("open tasks = %v, want %v: base watch queues no task", got, before)
		}
	})
}

// see SCENARIOS MG-24
func TestBaseWatchSkipsTheRead(t *testing.T) {
	parallel(t)
	watch := func(r *mergeRig) (readErr, err error) {
		var p config.Project
		r.onLoop(func(context.Context) { p = r.alpha() })
		return r.s.watchBase(r.t.Context(), p)
	}
	for _, tc := range []struct {
		name    string
		arrange func(*mergeRig)
		logs    string
	}{
		{"MG-24_a_held_project_lock_skips_the_read", func(r *mergeRig) {
			if err := r.st.AcquireLock(r.t.Context(), store.LockRequest{Project: projAlpha, Holder: "merge/a1",
				Lease: BaseWatchEvery}); err != nil {
				r.t.Fatal(err)
			}
		}, BaseWatchLockedLog},
		{"MG-24_a_standing_ci_hold_skips_the_read", func(r *mergeRig) {
			r.addTask(ownerTask("f1"))
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: CIFixTitle + baseMain,
					FixTask: "f1", BaseSHA: redSHA})
				return err
			})
		}, BaseWatchHeldLog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}, started: make(chan struct{}, 1)}
			r := watchRig(t, base, nil)
			r.start()
			tc.arrange(r)
			readErr, err := watch(r)
			if readErr != nil || err != nil {
				t.Fatalf("watchBase = %v, %v, want a silent skip", readErr, err)
			}
			if !r.logged(tc.logs)() {
				t.Errorf("log lacks %q:\n%s", tc.logs, r.logs.String())
			}
			if len(base.started) != 0 {
				t.Error("the base was read")
			}
		})
	}

	t.Run("MG-24_an_unwritable_project_lock_is_an_error", func(t *testing.T) {
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
		r.start()
		r.fault("project_locks", "INSERT")
		if readErr, err := watch(r); readErr != nil || err == nil || !strings.Contains(err.Error(), "take the project lock of "+projAlpha) {
			t.Errorf("watchBase = %v, %v, want only the lock error", readErr, err)
		}
	})

	t.Run("MG-24_an_unreadable_ci_hold_is_an_error_before_the_read", func(t *testing.T) {
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}, started: make(chan struct{}, 1)}
		r := watchRig(t, base, nil)
		r.unchecked.Store(true)
		r.start()
		var p config.Project
		r.onLoop(func(context.Context) { p = r.alpha() })
		restore := r.renamed(tableHolds)
		readErr, err := r.s.watchBase(t.Context(), p)
		restore()
		if readErr != nil || err == nil || !strings.Contains(err.Error(), tableHolds) {
			t.Errorf("watchBase = %v, %v, want only the hold read error", readErr, err)
		}
		if len(base.started) != 0 {
			t.Error("the base was read")
		}
	})

	t.Run("MG-24_a_lock_that_cannot_be_released_is_left_to_its_lease", func(t *testing.T) {
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}, nil)
		r.start()
		r.fault("project_locks", "DELETE")
		if readErr, err := watch(r); readErr != nil || err != nil {
			t.Fatalf("watchBase = %v, %v, want none", readErr, err)
		}
		if !r.logged("base watch lock not released")() {
			t.Errorf("log lacks the release failure:\n%s", r.logs.String())
		}
	})
}

// see SCENARIOS MG-24, MG-26
func TestBaseWatchFailsAfterTheRead(t *testing.T) {
	parallel(t)
	const (
		lastBase  = "SELECT base_sha FROM holds"
		holdsRead = "FROM holds WHERE project = ? AND lifted_at = 0"
		// taskCount numbers the fix task in the transaction that opens the hold.
		taskCount = "FROM task_tombstones WHERE project"
	)
	for _, tc := range []struct {
		name         string
		after, match string
		look         bool // the failure is the unread base's, not the watch's
		want         string
		held         int
	}{
		{"MG-24_an_unreadable_last_hold_base_is_an_error", "", lastBase, false, "read the last ci hold base", 0},
		{"MG-26_unreadable_open_tasks_are_a_failed_look_for_the_fix", "", "FROM tasks WHERE state NOT IN", true,
			readOpenTasks, 0},
		{"MG-26_unreadable_holds_are_a_failed_look_for_the_fix", lastBase, holdsRead, true, "read the holds of", 0},
		{"MG-24_an_unreadable_hold_after_it_opened_is_an_error", taskCount, holdsRead, false, "read the holds of", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
			q := &queryFault{}
			r.storeOpts = append(r.storeOpts, store.WithReadHook(q.read))
			r.reopen()
			r.unchecked.Store(true)
			r.start()
			var p config.Project
			r.onLoop(func(context.Context) { p = r.alpha() })
			r.noBackground()
			q.setAfter(tc.after, tc.match, 0)
			readErr, err := r.s.watchBase(t.Context(), p)
			q.set("", 0)
			got, other := err, readErr
			if tc.look {
				got, other = readErr, err
			}
			if other != nil || !errors.Is(got, errStoreFault) || !strings.Contains(got.Error(), tc.want) {
				t.Errorf("watchBase = %v, %v, want one error with %q (failed look: %t)", readErr, err, tc.want, tc.look)
			}
			if n := r.ciHoldsSet(); n != tc.held {
				t.Errorf("hold_set events = %d, want %d", n, tc.held)
			}
		})
	}
}

// see SCENARIOS MG-24
func TestBaseWatchCannotBeArmed(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name  string
		fault func(*harness, *queryFault)
		want  string
	}{
		{"unreadable_timers", func(_ *harness, q *queryFault) { q.set("FROM timers", 0) }, readArmed},
		{"unwritable_timers", func(h *harness, _ *queryFault) { h.fault(tableTimers, "INSERT") }, "arm the base watch of " + projAlpha},
	} {
		t.Run("MG-24_"+tc.name+"_fail_the_arming", func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			h.start()
			h.quiet()
			tc.fault(h, q)
			var err error
			h.onLoop(func(ctx context.Context) {
				h.s.d.BaseCI = &fakeBaseCI{} // set after the start, so no timer is armed yet
				err = h.s.armBaseWatch(ctx, projAlpha)
				h.s.d.BaseCI = nil
			})
			q.set("", 0)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("armBaseWatch = %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// see SCENARIOS MG-24
func TestBaseWatchOneReadAtATime(t *testing.T) {
	base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}, started: make(chan struct{}, 1), release: make(chan struct{})}
	r := watchRig(t, base, nil)
	r.start()
	r.clk.Advance(BaseWatchEvery)
	<-base.started
	r.advance(BaseWatchEvery)
	close(base.release)
	r.until(r.loggedN(BaseWatchDoneLog, 1))
	r.quiet()
	if len(base.started) != 0 {
		t.Error("a tick while the base read was in flight started a second read")
	}
	if n := r.ciHoldsSet(); n != 1 {
		t.Errorf("hold_set events = %d, want 1", n)
	}
}

func TestBaseWatchOpensNoHold(t *testing.T) {
	parallel(t)
	headOnly := func(c *config.Config) { c.Projects[0].Merge.HeadOnlyChecks = []string{checkTrailer} }
	for _, tc := range []struct {
		name string
		head forge.BranchHead
		cfg  func(*config.Config)
	}{
		{"MG-25_a_green_base_head_opens_no_hold", greenBase(), nil},
		{"MG-25_an_unsettled_base_head_opens_no_hold", unsettledBase(), nil},
		{"MG-25_a_head_red_only_on_head_only_checks_opens_no_hold", trailerRed(), headOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{tc.head}}, tc.cfg)
			r.start()
			r.tick(1)
			r.tick(2)
			if hs := r.holds(); len(hs) != 0 {
				t.Errorf("holds = %+v, want none", hs)
			}
			if n := r.ciHoldsSet(); n != 0 {
				t.Errorf("hold_set events = %d, want none", n)
			}
		})
	}

	t.Run("MG-25_a_red_head_whose_ci_hold_was_lifted_opens_no_hold_again", func(t *testing.T) {
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
		r.addTask(ownerTask("f1"))
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			id, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: CIFixTitle + baseMain,
				FixTask: "f1", BaseSHA: redSHA})
			if err != nil {
				return err
			}
			return tx.LiftHold(ctx, id)
		})
		r.start()
		r.tick(1)
		r.until(r.loggedN(CIHoldSkippedLog, 1))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none for the lifted head", hs)
		}
		if n := r.ciHoldsSet(); n != 1 {
			t.Errorf("hold_set events = %d, want only the seeded one", n)
		}
	})

	t.Run("MG-26_an_unreadable_base_notes_the_owner_once_and_opens_no_hold", func(t *testing.T) {
		base := &fakeBaseCI{}
		base.fail(errBaseCI)
		r := watchRig(t, base, nil)
		r.start()
		r.advance(BaseWatchEvery)
		r.until(r.loggedN(BaseWatchUnreadLog, 1))
		r.until(func() bool { return r.notesOf("") == 1 })
		r.advance(BaseWatchEvery)
		r.until(r.loggedN(BaseWatchUnreadLog, 2))
		r.quiet()
		if n := r.notesOf(""); n != 1 {
			t.Errorf("notes = %d, want one until a read succeeds", n)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none on an unreadable base", hs)
		}
	})

	t.Run("UT-19_the_unreadable_base_note_says_merge_stop", func(t *testing.T) {
		base := &fakeBaseCI{}
		base.fail(errBaseCI)
		r := watchRig(t, base, nil)
		r.start()
		r.tick(1)
		r.until(func() bool { return r.notesOf("") == 1 })
		r.wantNote("base watch of alpha: CI of main unreadable: ",
			"; no merge stop opens until a read succeeds, 'fanin hold add ci' opens one by hand")
	})

	t.Run("MG-26_a_read_after_an_unreadable_one_notes_the_next_failure_again", func(t *testing.T) {
		base := &fakeBaseCI{}
		base.fail(errBaseCI)
		r := watchRig(t, base, nil)
		r.start()
		r.tick(1)
		r.until(func() bool { return r.notesOf("") == 1 })
		base.fail(nil)
		base.set(greenBase())
		r.tick(2)
		base.fail(errBaseCI)
		r.advance(BaseWatchEvery)
		r.until(func() bool { return r.notesOf("") == 2 })
	})
}

// pendingThenLog answers the failed log of a commit with ErrRunPending until the run concludes, then with log.
type pendingThenLog struct {
	fakeBaseLog
	pending int
}

func (f *pendingThenLog) FailedLogOn(ctx context.Context, p config.Project, sha string) (string, error) {
	f.mu.Lock()
	wait := f.pending > 0
	if wait {
		f.pending--
	}
	f.mu.Unlock()
	if wait {
		return "", fmt.Errorf("%w: a run on %s has not concluded", forge.ErrRunPending, sha)
	}
	return f.fakeBaseLog.FailedLogOn(ctx, p, sha)
}

// see SCENARIOS GH-74
func TestBaseWatchWaitsForTheRunLog(t *testing.T) {
	parallel(t)
	const failLines = "--- FAIL: TestClashMergeBackstop/CH-37 (0.01s)\n    clash_test.go:263: want 1 got 0\nFAIL\n"
	t.Run("GH-74_a_run_that_concludes_after_the_red_check_gives_a_fix_task_with_its_log", func(t *testing.T) {
		fl := &pendingThenLog{fakeBaseLog: fakeBaseLog{log: failLines}, pending: 1}
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
		r.failLog = fl
		r.start()
		r.tick(1)
		r.until(r.loggedN(BaseWatchPendingLog, 1))
		if hs, ids := r.holds(), r.taskIDs(); len(hs) != 0 || len(ids) != 0 {
			t.Fatalf("holds = %+v, tasks = %v, want none while the run has not concluded", hs, ids)
		}
		r.tick(2)
		r.until(func() bool { return len(r.holds()) == 1 })
		fix := r.task(r.holds()[0].FixTask)
		if !strings.Contains(fix.Prompt, "TestClashMergeBackstop/CH-37") || strings.Contains(fix.Prompt, "unreadable") {
			t.Errorf("prompt = %q, want the failing test and no unreadable text", fix.Prompt)
		}
	})

	t.Run("GH-74_a_red_with_no_run_at_all_still_says_unreadable", func(t *testing.T) {
		fl := &fakeBaseLog{err: fmt.Errorf("%w: no failed run", forge.ErrNotFound)}
		r := watchRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, nil)
		r.failLog = fl
		r.start()
		r.tick(1)
		r.until(func() bool { return len(r.holds()) == 1 })
		if p := r.task(r.holds()[0].FixTask).Prompt; !strings.Contains(p, "unreadable") {
			t.Errorf("prompt = %q, want the unreadable text", p)
		}
	})
}
