package sched

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	headA = "aaaaaaa1111"
	headB = "bbbbbbb2222"
	headC = "ccccccc3333"
	// stackPR is the PR of the stacked task a2 once it has one.
	stackPR   = 77
	predFile  = "internal/x/pred.go"
	otherFile = "internal/y/other.go"
)

var errStackGit = errors.New("fatal: bad object")

// fakeStack is a fakeBranchWork that also reads and replays stacked branches.
type fakeStack struct {
	*fakeBranchWork
	smu sync.Mutex
	// moved and touched answer StackDiff, contained the heads the worktree holds, diffErr fails it.
	moved, touched []string
	contained      map[string]bool
	diffErr        error
	diffs          []string
	// hold, when set, keeps the first StackDiff from answering until it is closed; entered is signalled then.
	hold, entered chan struct{}
	replay        ReplayResult
	replayErr     error
	replays       []ReplayRequest
	filesErr      error
}

func (f *fakeStack) StackFiles(context.Context, config.Project, string, string) ([]string, error) {
	offLoop("StackWork.StackFiles")
	if f.filesErr != nil {
		return nil, f.filesErr
	}
	return []string{predFile}, nil
}

func (f *fakeStack) StackDiff(_ context.Context, _, _, from, to string) (StackDiff, error) {
	offLoop("StackWork.StackDiff")
	f.smu.Lock()
	f.diffs = append(f.diffs, from+".."+to)
	hold := f.hold
	f.hold = nil
	f.smu.Unlock()
	if hold != nil {
		f.entered <- struct{}{}
		<-hold
	}
	f.smu.Lock()
	defer f.smu.Unlock()
	return StackDiff{Contained: f.contained[to], Moved: f.moved, Touched: f.touched}, f.diffErr
}

func (f *fakeStack) Replay(_ context.Context, _ config.Project, req ReplayRequest) (ReplayResult, error) {
	offLoop("StackWork.Replay")
	f.smu.Lock()
	defer f.smu.Unlock()
	f.replays = append(f.replays, req)
	return f.replay, f.replayErr
}

func (f *fakeStack) set(fn func()) {
	f.smu.Lock()
	defer f.smu.Unlock()
	fn()
}

func (f *fakeStack) replayed() []ReplayRequest {
	f.smu.Lock()
	defer f.smu.Unlock()
	return slices.Clone(f.replays)
}

func (f *fakeStack) compared() []string {
	f.smu.Lock()
	defer f.smu.Unlock()
	return slices.Clone(f.diffs)
}

// stackRig is a serial project with chain.stack where a1 gates PR 42 at headA; no gate reads the forge by itself.
type stackRig struct {
	*harness
	fs *fakeStack
}

func newStackRig(t *testing.T, change ...func(*config.Project)) *stackRig {
	t.Helper()
	h := serialHarness(t, true)
	p := &h.cfg.Projects[0]
	p.Chain.Stack = true
	for _, fn := range change {
		fn(p)
	}
	r := &stackRig{harness: h, fs: &fakeStack{fakeBranchWork: &fakeBranchWork{rt: h.rt}, moved: []string{predFile},
		contained: map[string]bool{}, replay: ReplayResult{Head: headC}}}
	h.branches = r.fs
	h.withOwner()
	h.seedGating("a1")
	r.headAt("a1", headA)
	return r
}

// headAt records head as the PR head the gate read for id.
func (r *stackRig) headAt(id model.TaskID, head string) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetGateRecord(ctx, model.GateRecord{TaskID: id, Phase: model.GatePhaseCI, Since: epoch, ReadAt: r.clk.Now(),
			Reading: model.GateReading{Head: head}})
	})
}

func afterTask(id model.TaskID, after ...model.TaskID) model.Task {
	t := ownerTask(id)
	t.After = after
	return t
}

// stacked starts a2 on a1 and returns its working run.
func (r *stackRig) stacked() model.Run {
	r.t.Helper()
	r.addTask(afterTask("a2", "a1"))
	r.start()
	r.until(r.runIn(RunID("a2", 1), model.RunWorking))
	r.noBackground()
	return r.run(RunID("a2", 1))
}

func (r *stackRig) stack(id model.RunID) model.RunStack {
	r.t.Helper()
	st, ok, err := r.st.RunStack(r.t.Context(), id)
	if err != nil || !ok {
		r.t.Fatalf("RunStack(%s) = %v, %v", id, ok, err)
	}
	return st
}

// stackNudges counts the recorded stack nudges of id.
func (r *stackRig) stackNudges(id model.TaskID) int {
	r.t.Helper()
	evs, err := r.st.TaskEventsOfType(r.t.Context(), id, model.EventWorkerNudged)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Attrs[model.AttrKind] == string(model.NudgeKindStack) {
			n++
		}
	}
	return n
}

// mergeOne ends the gating task id as merged.
func (r *stackRig) mergeOne(id model.TaskID) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: projAlpha, TaskID: id,
			Detail: MergedDetail + "#42"}); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, RunID(id, 1), model.RunSucceeded, MergedDetail); err != nil {
			return err
		}
		for _, to := range []model.TaskState{model.TaskPostMerge, model.TaskDone} {
			if err := tx.SetTaskState(ctx, id, to, MergedDetail); err != nil {
				return err
			}
		}
		return nil
	})
}

var pushedA2 = model.Result{Kind: model.ResultPushed, Branch: headBranch}

// waits reports the stacked run done and waits until the report is accepted.
func (r *stackRig) waits(run model.Run) {
	r.t.Helper()
	r.report(run, pushedA2)
	r.until(func() bool { return r.stack(run.ID).Done != "" })
	r.noBackground()
}

// see SCENARIOS CH-78
func TestStackStart(t *testing.T) {
	t.Run("CH-78_a_task_starts_on_the_head_of_its_gating_predecessor", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		want := model.RunStack{RunID: run.ID, TaskID: "a2", Project: projAlpha, On: "a1", Branch: heldBranch, PR: heldPR,
			Synced: headA, Head: headA}
		if diff := cmp.Diff(want, r.stack(run.ID)); diff != "" {
			t.Errorf("stack (-want +got):\n%s", diff)
		}
		spec := r.startSpec(run.Worker.Agent)
		if spec.From != headA || spec.FromBranch != heldBranch {
			t.Errorf("worktree from %q of %q, want %q of %q", spec.From, spec.FromBranch, headA, heldBranch)
		}
		for _, part := range []string{"a1", heldBranch, predFile, "Never revert", "Open no PR"} {
			if !strings.Contains(spec.Prompt, part) {
				t.Errorf("prompt lacks %q", part)
			}
		}
	})

	t.Run("CH-78_unreadable_files_of_the_predecessor_do_not_stop_the_start", func(t *testing.T) {
		r := newStackRig(t)
		r.fs.filesErr = errStackGit
		run := r.stacked()
		if got := r.startSpec(run.Worker.Agent).Prompt; !strings.Contains(got, "git diff --name-only") {
			t.Error("the prompt does not say how to list the files")
		}
	})

	held := map[string]func(*stackRig){
		"CH-78_without_chain_stack_it_waits_for_the_merge": func(r *stackRig) {
			r.cfg.Projects[0].Chain.Stack = false
			r.addTask(afterTask("a2", "a1"))
		},
		"CH-78_a_predecessor_without_a_PR_holds_it": func(r *stackRig) {
			r.sql(`UPDATE tasks SET state = 'needs_owner' WHERE id = 'a1'`)
			r.addTask(afterTask("a2", "a1"))
		},
		"CH-78_an_unread_head_holds_it": func(r *stackRig) {
			r.sql(`DELETE FROM task_gate`)
			r.addTask(afterTask("a2", "a1"))
		},
		"CH-79_two_unfinished_after_tasks_hold_it": func(r *stackRig) {
			r.seedPR("b1", model.TaskGating, model.PriorityNormal, 43)
			r.addTask(afterTask("a2", "a1", "b1"))
		},
		"CH-78_a_verified_edge_holds_it": func(r *stackRig) {
			task := afterTask("a2", "a1")
			task.AfterVerified = []model.TaskID{"a1"}
			r.addTask(task)
		},
	}
	for name, seed := range held {
		t.Run(name, func(t *testing.T) {
			r := newStackRig(t)
			seed(r)
			r.start()
			r.assertQueued("a2")
		})
	}

	t.Run("CH-79_a_second_stacked_task_stays_queued", func(t *testing.T) {
		r := newStackRig(t, func(p *config.Project) { p.MaxParallel, p.Serial, p.MaxActivePRs = 4, false, 4 })
		r.stacked()
		r.addTask(afterTask("a3", "a1"))
		r.addTask(afterTask("a4", "a2"))
		r.assertQueued("a3")
		r.assertQueued("a4")
	})
}

// see SCENARIOS CH-80 to CH-82
func TestStackSync(t *testing.T) {
	t.Run("CH-80_moves_in_a_shared_file_are_one_nudge_for_the_newest_head", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		hold, entered := make(chan struct{}), make(chan struct{}, 1)
		r.fs.set(func() { r.fs.touched, r.fs.hold, r.fs.entered = []string{predFile}, hold, entered })
		r.headAt("a1", headB)
		r.await(entered)
		r.headAt("a1", headC)
		close(hold)
		sent := r.nudged(run.Worker.Agent, 1)
		r.noBackground()
		if got := r.stackNudges("a2"); got != 1 || !strings.Contains(sent[0], model.ShortHead(headC)) ||
			!strings.Contains(sent[0], predFile) {
			t.Errorf("nudges = %d, first %q, want one that names %s and %s", got, sent[0], headC, predFile)
		}
	})

	t.Run("CH-80_a_move_inside_allowed_paths_is_shared", func(t *testing.T) {
		r := newStackRig(t)
		r.addTask(func() model.Task { x := afterTask("a2", "a1"); x.AllowedPaths = []string{"internal/x/**"}; return x }())
		r.start()
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		r.headAt("a1", headB)
		r.until(func() bool { return r.stackNudges("a2") == 1 })
	})

	t.Run("CH-81_a_move_in_other_files_is_no_nudge_and_shows_behind", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.fs.set(func() { r.fs.touched = []string{otherFile} })
		r.headAt("a1", headB)
		r.until(func() bool { return r.stack(run.ID).Told == headB })
		r.noBackground()
		if got := r.stackNudges("a2"); got != 0 {
			t.Errorf("stack nudges = %d, want none", got)
		}
		if got := r.stack(run.ID).Text(); got != "behind a1" {
			t.Errorf("text = %q, want behind a1", got)
		}
	})

	t.Run("CH-82_a_failed_comparison_nudges_once_and_is_logged", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.fs.set(func() { r.fs.diffErr = errStackGit })
		r.headAt("a1", headB)
		r.nudged(run.Worker.Agent, 1)
		r.until(r.logged(stackCompareFailed))
		r.noBackground()
		if got := r.stackNudges("a2"); got != 1 {
			t.Errorf("stack nudges = %d, want 1", got)
		}
	})

	t.Run("CH-80_a_merged_head_is_recorded_as_synced", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.fs.set(func() { r.fs.touched = []string{predFile} })
		r.headAt("a1", headB)
		r.nudged(run.Worker.Agent, 1)
		r.noBackground()
		r.fs.set(func() { r.fs.contained[headB] = true })
		r.advance(StackRecheck)
		r.until(func() bool { return r.stack(run.ID).Synced == headB })
		if got := r.stackNudges("a2"); got != 1 {
			t.Errorf("stack nudges = %d, want 1", got)
		}
	})
}

// see SCENARIOS CH-83, CH-84
func TestStackReport(t *testing.T) {
	t.Run("CH-83_done_while_behind_is_sent_back_once", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.headAt("a1", headB)
		r.until(func() bool { return r.stack(run.ID).Told == headB })
		r.report(run, pushedA2)
		r.nudged(run.Worker.Agent, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.noBackground()
		r.waits(run)
		if got := r.stackNudges("a2"); got != 1 {
			t.Errorf("stack nudges = %d, want 1", got)
		}
	})

	t.Run("CH-84_a_finished_run_waits_without_a_PR_or_a_question", func(t *testing.T) {
		r := newStackRig(t, func(p *config.Project) { p.Forge = "gt" })
		g := newGiteaOpener(t, http.StatusOK, nil, []string{"feat: a2\n"})
		r.opener = g
		run := r.stacked()
		r.waits(run)
		for range 5 {
			r.advance(ReconcileEvery)
		}
		r.noBackground()
		if got := g.posts(); len(got) != 0 {
			t.Errorf("opened PRs = %v, want none before the merge", got)
		}
		if got := r.task("a2").State; got != model.TaskRunning {
			t.Errorf("a2 = %s, want it waiting in %s", got, model.TaskRunning)
		}
		if got := r.events("a2", model.EventUndriven); len(got) != 0 {
			t.Errorf("undriven = %q, want none", got)
		}
	})

	t.Run("CH-84_a_shared_move_sends_a_waiting_run_back", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.waits(run)
		r.fs.set(func() { r.fs.touched = []string{predFile} })
		r.headAt("a1", headB)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.nudged(run.Worker.Agent, 1)
	})
}

// see SCENARIOS CH-85, CH-86
func TestStackLand(t *testing.T) {
	t.Run("CH-85_the_merge_replays_the_branch_and_the_worker_opens_the_PR", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.waits(run)
		if got := r.fs.replayed(); len(got) != 0 {
			t.Fatalf("replays before the merge = %v, want none", got)
		}
		r.mergeOne("a1")
		text := r.nudged(run.Worker.Agent, 1)[0]
		if !strings.Contains(text, "has merged") || !strings.Contains(text, "done_pr") {
			t.Errorf("nudge = %q, want the landed nudge", text)
		}
		got := r.fs.replayed()
		if len(got) != 1 || got[0].Synced != headA || got[0].Branch == "" {
			t.Errorf("replays = %+v, want one after %s", got, headA)
		}
		if st := r.stack(run.ID); st.Ended != model.StackLanded {
			t.Errorf("ended = %q, want landed", st.Ended)
		}
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: stackPR})
		r.until(r.taskIn("a2", model.TaskGating))
	})

	t.Run("CH-85_fanind_opens_the_PR_of_a_landed_gitea_branch", func(t *testing.T) {
		r := newStackRig(t, func(p *config.Project) { p.Forge = "gt" })
		g := newGiteaOpener(t, http.StatusOK, nil, []string{"feat: a2\n"})
		r.opener = g
		r.waits(r.stacked())
		r.mergeOne("a1")
		r.until(func() bool { return len(g.posts()) == 1 })
		r.until(r.taskIn("a2", model.TaskGating))
	})

	t.Run("CH-85_no_replay_under_a_live_worker", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.mergeOne("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.quiet()
		if got := r.fs.replayed(); len(got) != 0 {
			t.Fatalf("replays = %v, want none while the worker works", got)
		}
		r.report(run, pushedA2)
		r.until(func() bool { return len(r.fs.replayed()) == 1 })
	})

	t.Run("CH-86_a_conflict_goes_to_the_worker_with_its_files", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.waits(run)
		r.fs.set(func() { r.fs.replay = ReplayResult{Conflicts: []string{predFile}} })
		r.mergeOne("a1")
		text := r.nudged(run.Worker.Agent, 1)[0]
		if !strings.Contains(text, "conflicts with the base branch") || !strings.Contains(text, predFile) {
			t.Errorf("nudge = %q, want the conflict nudge with %s", text, predFile)
		}
		if st := r.stack(run.ID); st.Ended != model.StackConflict {
			t.Errorf("ended = %q, want conflict", st.Ended)
		}
	})

	t.Run("CH-85_uncommitted_work_goes_back_to_the_worker", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.waits(run)
		r.fs.set(func() { r.fs.replay = ReplayResult{Dirty: []string{otherFile}} })
		r.mergeOne("a1")
		if text := r.nudged(run.Worker.Agent, 1)[0]; !strings.Contains(text, otherFile) {
			t.Errorf("nudge = %q, want it to name %s", text, otherFile)
		}
	})

	t.Run("CH-85_a_replay_that_keeps_failing_asks_the_owner_once", func(t *testing.T) {
		r := newStackRig(t)
		r.waits(r.stacked())
		r.fs.set(func() { r.fs.replayErr = errStackGit })
		r.mergeOne("a1")
		for n := 1; n < StackReplayTries; n++ {
			r.until(func() bool { return len(r.fs.replayed()) >= n })
			r.noBackground()
			r.advance(RetryAfter)
		}
		r.until(r.taskIn("a2", model.TaskNeedsOwner))
		r.noBackground()
		if qs := r.openQuestions(); len(qs) != 1 || !strings.Contains(r.lastTaskDetail("a2"), StackReplayDetail) {
			t.Errorf("questions = %v, want one about the replay", qs)
		}
	})
}

// see SCENARIOS CH-87
func TestStackOrphan(t *testing.T) {
	for state, end := range map[model.TaskState]func(*stackRig){
		model.TaskCanceled: func(r *stackRig) { r.cancelTask("a1") },
		model.TaskFailed: func(r *stackRig) {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "fix"); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, "a1", model.TaskFailed, "gone")
			})
		},
	} {
		t.Run(fmt.Sprintf("CH-87_a_%s_predecessor_is_exactly_one_question", state), func(t *testing.T) {
			r := newStackRig(t)
			run := r.stacked()
			end(r)
			r.until(r.taskIn("a2", model.TaskNeedsOwner))
			r.noBackground()
			r.advance(ReconcileEvery)
			if got := r.events("a2", model.EventQuestionAsked); len(got) != 1 {
				t.Errorf("questions = %q, want one", got)
			}
			if st := r.stack(run.ID); st.Ended != model.StackOrphaned {
				t.Errorf("ended = %q, want orphaned", st.Ended)
			}
		})
	}

	t.Run("CH-87_a_fix_round_of_the_predecessor_leaves_the_stacked_task_alone", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, RunID("a1", 1), model.RunWorking, "fix"); err != nil {
				return err
			}
			if err := armTimers(ctx, tx, r.cfg.Projects[0], "a1", r.clk.Now(), TimerStall, TimerTimeout); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "a1", model.TaskRunning, "fix")
		})
		r.quiet()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want it working", got)
		}
		if st := r.stack(run.ID); st.Ended != "" {
			t.Errorf("ended = %q, want an active stack", st.Ended)
		}
	})
}

// see SCENARIOS CH-88
func TestStackRestart(t *testing.T) {
	t.Run("CH-88_a_restart_keeps_the_relation_and_the_synced_head", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.fs.set(func() { r.fs.touched = []string{otherFile} })
		r.headAt("a1", headB)
		r.until(func() bool { return r.stack(run.ID).Told == headB })
		r.noBackground()
		want := r.stack(run.ID)
		r.stop()
		r.restartWith(func(*fakeRuntime) { r.withOwner() })
		r.quiet()
		if diff := cmp.Diff(want, r.stack(run.ID)); diff != "" {
			t.Errorf("stack after the restart (-want +got):\n%s", diff)
		}
	})

	t.Run("CH-88_a_waiting_run_still_lands_after_a_restart", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.waits(run)
		r.stop()
		r.restartWith(func(*fakeRuntime) { r.withOwner() })
		r.mergeOne("a1")
		r.until(func() bool { return r.stack(run.ID).Ended == model.StackLanded })
	})
}

// requeue ends the stacked run and queues its task again.
func (r *stackRig) requeue(run model.Run) {
	r.t.Helper()
	timers, err := r.st.ArmedTimers(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	timers = slices.DeleteFunc(timers, func(tm store.Timer) bool { return tm.TaskID != "a2" })
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := disarm(ctx, tx, timers); err != nil {
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunCanceled, "parked"); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a2", model.TaskPaused, "parked"); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a2", model.TaskQueued, "resumed")
	})
}

// see SCENARIOS CH-85, CH-86, CH-88
func TestStackQueuedAgain(t *testing.T) {
	t.Run("CH-88_the_next_run_keeps_the_relation_while_the_predecessor_is_open", func(t *testing.T) {
		r := newStackRig(t)
		r.requeue(r.stacked())
		r.until(r.runIn(RunID("a2", 2), model.RunWorking))
		if st := r.stack(RunID("a2", 2)); st.On != "a1" || st.Synced != headA || st.Ended != "" {
			t.Errorf("stack = %+v, want the one of the first run", st)
		}
		if got := r.startSpec(r.run(RunID("a2", 2)).Worker.Agent).Prompt; !strings.Contains(got, "Open no PR") {
			t.Error("the prompt of the next run lacks the stack rules")
		}
	})

	for name, c := range map[string]struct {
		res  ReplayResult
		err  error
		end  model.StackEnd
		want string
	}{
		"CH-85_its_branch_lands_before_the_next_run":       {ReplayResult{Head: headC}, nil, model.StackLanded, "replayed your commits"},
		"CH-86_a_conflict_goes_to_the_next_run":            {ReplayResult{Conflicts: []string{predFile}}, nil, model.StackConflict, predFile},
		"CH-86_a_replay_that_keeps_failing_goes_there_too": {ReplayResult{}, errStackGit, model.StackConflict, errStackGit.Error()},
		"CH-86_uncommitted_work_goes_there_too":            {ReplayResult{Dirty: []string{otherFile}}, nil, model.StackConflict, "uncommitted"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newStackRig(t)
			run := r.stacked()
			r.fs.set(func() { r.fs.replay, r.fs.replayErr = c.res, c.err })
			r.mergeOne("a1")
			r.requeue(run)
			for n := 1; r.stack(run.ID).Ended == ""; n++ {
				r.until(func() bool { return len(r.fs.replayed()) >= n })
				r.noBackground()
				r.advance(RetryAfter)
			}
			r.until(r.runIn(RunID("a2", 2), model.RunWorking))
			if got := r.stack(run.ID).Ended; got != c.end {
				t.Errorf("ended = %q, want %q", got, c.end)
			}
			got := r.startSpec(r.run(RunID("a2", 2)).Worker.Agent).Prompt
			if !strings.Contains(got, c.want) || strings.Contains(got, "Open no PR") {
				t.Errorf("prompt lacks %q or keeps the stack rules", c.want)
			}
		})
	}
}

// see SCENARIOS CH-84, CH-85, CH-87
func TestStackEdges(t *testing.T) {
	t.Run("CH-84_a_reported_PR_is_gated_after_the_merge_only", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: stackPR})
		r.until(func() bool { return r.stack(run.ID).Done != "" })
		r.noBackground()
		if got := r.task("a2").State; got != model.TaskRunning {
			t.Fatalf("a2 = %s before the merge, want running", got)
		}
		r.mergeOne("a1")
		r.until(r.taskIn("a2", model.TaskGating))
	})

	t.Run("CH-87_a_superseded_predecessor_hands_the_stack_to_its_replacement", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.seedPR("b1", model.TaskGating, model.PriorityNormal, 43)
		r.headAt("b1", headB)
		r.sql(`UPDATE tasks SET state = 'canceled', superseded_by = 'b1' WHERE id = 'a1'`)
		r.advance(ReconcileEvery)
		r.until(func() bool { return r.stack(run.ID).On == "b1" })
		if st := r.stack(run.ID); st.PR != 43 || st.Head != headB || st.Ended != "" {
			t.Errorf("stack = %+v, want it on PR 43 at %s", st, headB)
		}
		if got := r.events("a2", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions = %q, want none", got)
		}
	})

	t.Run("CH-85_a_worktree_that_stays_dirty_asks_the_owner", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.waits(run)
		r.fs.set(func() { r.fs.replay = ReplayResult{Dirty: []string{otherFile}} })
		r.mergeOne("a1")
		for n := 1; n < StackReplayTries; n++ {
			r.nudged(run.Worker.Agent, n)
			r.until(r.runIn(run.ID, model.RunWorking))
			r.noBackground()
			r.report(run, pushedA2)
		}
		r.until(r.taskIn("a2", model.TaskNeedsOwner))
	})

	t.Run("CH-83_a_report_that_already_holds_the_new_head_is_accepted", func(t *testing.T) {
		r := newStackRig(t)
		run := r.stacked()
		r.fs.set(func() { r.fs.touched = []string{otherFile} })
		r.headAt("a1", headB)
		r.until(func() bool { return r.stack(run.ID).Told == headB })
		r.fs.set(func() { r.fs.contained[headB] = true })
		r.report(run, pushedA2)
		r.until(func() bool { return r.stack(run.ID).Synced == headB })
		if got := r.stackNudges("a2"); got != 0 {
			t.Errorf("stack nudges = %d, want none", got)
		}
	})
}
