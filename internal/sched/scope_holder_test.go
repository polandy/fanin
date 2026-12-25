package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// holderRig starts task a1 holding widenBase after b1 holding plainFiles: b1 waits on the paused z1 and stays
// queued without a run, or, when running is set, runs before a1 starts.
func holderRig(t *testing.T, running bool) (*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, widenConfig(), nil)
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, recorded: r.ended, changed: slices.Clone(plainFiles)}
	r.branches = r.bw
	r.start()
	b := ownerTask("b1")
	b.AllowedPaths = plainFiles
	if running {
		r.addTask(b)
		r.until(r.runIn(RunID("b1", 1), model.RunWorking))
	} else {
		z := ownerTask("z1")
		z.State = model.TaskPaused
		r.addTask(z)
		b.After = []model.TaskID{"z1"}
		r.addTask(b)
	}
	a := ownerTask("a1")
	a.AllowedPaths = widenBase
	r.addTask(a)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// untilWidenedOrReplaced waits until a1's scope is widened or a1 is canceled for a replacement.
func (r *mergeRig) untilWidenedOrReplaced() {
	r.t.Helper()
	r.until(func() bool {
		return len(r.events("a1", model.EventScopeWidened)) == 1 || r.task("a1").State == model.TaskCanceled
	})
}

// see SCENARIOS SC-29
func TestScopeWidenOverQueuedHolder(t *testing.T) {
	parallel(t)
	t.Run("SC-29_a_running_task_widens_onto_files_a_never_started_task_holds_and_the_holder_waits_for_it", func(t *testing.T) {
		r, run := holderRig(t, false)
		r.askScope(run, plainFiles)
		r.untilWidenedOrReplaced()
		r.drained()
		a1 := r.task("a1")
		if a1.State != model.TaskRunning || a1.SupersededBy != "" {
			t.Errorf("a1 %s superseded by %q, want running and not replaced", a1.State, a1.SupersededBy)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), a1.AllowedPaths); d != "" {
			t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
		b1 := r.task("b1")
		if d := cmp.Diff([]model.TaskID{"z1", "a1"}, b1.After); d != "" {
			t.Errorf("b1 after (-want +got):\n%s", d)
		}
		if d := cmp.Diff(plainFiles, b1.AllowedPaths); d != "" {
			t.Errorf("b1 allowed_paths (-want +got):\n%s", d)
		}
		if got := r.newTasks(); len(got) != 1 || got[0].ID != "z1" {
			t.Errorf("other tasks %+v, want only z1: no replacement", got)
		}
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != model.ScopeWiden || qs[0].AnsweredBy != model.AnsweredByFanin {
			t.Errorf("questions %+v, want one answered %q by %s", qs, model.ScopeWiden, model.AnsweredByFanin)
		}
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(ds, func(d model.Decision) bool {
			return d.TaskID == "a1" && d.DecidedBy == model.ActorFanind && strings.Contains(d.Why, "b1")
		}) {
			t.Errorf("decisions %+v, want one by fanind on a1 naming b1", ds)
		}
	})

	t.Run("SC-29_a_push_refused_on_files_a_never_started_task_holds_widens_and_nudges_on", func(t *testing.T) {
		r, run := holderRig(t, false)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		r.untilWidenedOrReplaced()
		r.drained()
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("a1 state = %s, want %s", got, model.TaskRunning)
		}
		if d := cmp.Diff([]model.TaskID{"z1", "a1"}, r.task("b1").After); d != "" {
			t.Errorf("b1 after (-want +got):\n%s", d)
		}
	})

	t.Run("SC-29_a_running_holder_keeps_the_replacement", func(t *testing.T) {
		r, run := holderRig(t, true)
		r.askScope(run, plainFiles)
		r.checkReplaced(plainFiles)
		if got := r.task("b1").After; len(got) != 0 {
			t.Errorf("b1 after = %v, want none", got)
		}
	})
}

// optimisticWidenConfig is widenConfig for a serial project with serial_parallel optimistic.
func optimisticWidenConfig() config.Config {
	cfg := widenConfig()
	p := &cfg.Projects[0]
	p.Serial, p.SerialParallel = true, config.SerialParallelOptimistic
	return cfg
}

// checkHolderKept checks that b1, which holds files, still lives with its scope.
func (r *mergeRig) checkHolderKept(files []string) {
	r.t.Helper()
	b1 := r.task("b1")
	if b1.State.Terminal() || b1.SupersededBy != "" {
		r.t.Errorf("b1 = %s superseded by %q, want it live and unreplaced", b1.State, b1.SupersededBy)
	}
	if d := cmp.Diff(files, b1.AllowedPaths); d != "" {
		r.t.Errorf("b1 allowed_paths (-want +got):\n%s", d)
	}
}

// see SCENARIOS CH-93
func TestSerialOptimisticWiden(t *testing.T) {
	parallel(t)
	t.Run("CH-93_a_push_refused_on_another_holders_paths_asks_the_owner_and_replaces_nothing", func(t *testing.T) {
		r, run := replaceRig(t, optimisticWidenConfig(), plainFiles, nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		r.until(func() bool {
			return len(r.events("a1", model.EventQuestionAsked)) == 1 || r.task("a1").State.Terminal()
		})
		r.drained()
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != "" || !strings.Contains(qs[0].Question, string(scope.RefusedSerialHolder)) {
			t.Errorf("questions = %+v, want one open question naming %q", qs, scope.RefusedSerialHolder)
		}
		r.checkNotReplaced(plainFiles)
		r.checkHolderKept(plainFiles)
	})

	t.Run("CH-93_a_scope_question_on_another_holders_paths_stays_with_the_owner", func(t *testing.T) {
		r, run := replaceRig(t, optimisticWidenConfig(), plainFiles, nil)
		r.askScope(run, plainFiles)
		r.drained()
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != "" {
			t.Errorf("questions = %+v, want the worker's question open for the owner", qs)
		}
		r.checkNotReplaced(plainFiles)
		r.checkHolderKept(plainFiles)
	})

	t.Run("CH-93_a_widening_into_free_paths_still_widens", func(t *testing.T) {
		r, run := replaceRig(t, optimisticWidenConfig(), []string{"other/"}, nil)
		r.askScope(run, plainFiles)
		r.untilWidenedOrReplaced()
		r.drained()
		if got := r.task("a1"); got.State.Terminal() || len(scope.Inside(got.AllowedPaths, plainFiles)) != len(plainFiles) {
			t.Errorf("a1 %s allowed_paths = %v, want it live and widened by %v", got.State, got.AllowedPaths, plainFiles)
		}
	})
}

// otherPR is a PR of b1 besides prNumber; no test gates it.
const otherPR = prNumber + 1

// blockedOnKey is a report that names neither a PR nor a branch.
var blockedOnKey = model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which key?"}

// headViews answers PRView with the head branch of each PR; one without a head fails.
type headViews map[int]string

func (v headViews) PRView(_ context.Context, _ config.Project, pr int) (forge.PR, error) {
	offLoop("PRViews.PRView")
	head, ok := v[pr]
	if !ok {
		return forge.PR{}, errNoForge
	}
	return forge.PR{Repo: repoAlpha, Number: pr, State: forge.StateOpen, HeadBranch: head, HeadSHA: pushedHead}, nil
}

// pushedHead is the head of a holder's branch on origin.
const pushedHead = "c0ffee1"

// movedViews answers every PR on another head commit than origin's.
type movedViews struct{ headViews }

func (v movedViews) PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error) {
	view, err := v.headViews.PRView(ctx, p, pr)
	view.HeadSHA = "0ddba11"
	return view, err
}

// forkViews answers every PR as one of a fork.
type forkViews struct{ headViews }

func (v forkViews) PRView(ctx context.Context, p config.Project, pr int) (forge.PR, error) {
	view, err := v.headViews.PRView(ctx, p, pr)
	view.Fork = true
	return view, err
}

// readHook is a diffBranchWork that calls hook during the diff read.
type readHook struct {
	*diffBranchWork
	hook func()
}

func (h *readHook) BranchFiles(ctx context.Context, p config.Project, tree, branch string) (BranchDiff, error) {
	h.hook()
	return h.diffBranchWork.BranchFiles(ctx, p, tree, branch)
}

// reports lets the worker of run report each result in turn; one after the first is late, or dropped as a repeat.
func (r *mergeRig) reports(run model.Run, results ...model.Result) {
	r.t.Helper()
	rep := report.New(r.st, r.clk, slog.New(slog.DiscardHandler))
	for i, res := range results {
		err := rep.Report(r.t.Context(), run.ID, string(run.Token), res)
		if late := errors.Is(err, report.ErrResultStands); late != (i > 0) || err != nil && !late {
			r.t.Fatalf("report %d = %v", i, err)
		}
		if i == 0 && res.Kind == model.ResultDonePR {
			// The rig gives a pending gate no waits, so a done_pr ends in the owner's hands.
			r.until(r.taskIn("b1", model.TaskNeedsOwner))
		}
		r.drained()
	}
}

// holderCase is one state of the holder b1 on branch and what it does to a widening by globFile; "" widens.
type holderCase struct {
	name   string
	branch string
	views  PRViews
	act    func(r *mergeRig, run model.Run)
	rule   scope.Refusal
}

// check runs c: b1's only run has recorded its branch, act happens, then a1 asks for globFile.
func (c holderCase) check(t *testing.T) {
	t.Run(c.name, func(t *testing.T) {
		r, run := prHolderRig(t, c.branch, c.views, nil)
		b1 := r.run(RunID("b1", 1))
		r.sql(`UPDATE runs SET branch = '` + c.branch + `' WHERE task_id = 'b1'`)
		c.act(r, b1)
		r.askScope(run, []string{globFile})
		r.checkWeighed(c.rule)
	})
}

// says is an act that reports results.
func says(results ...model.Result) func(*mergeRig, model.Run) {
	return func(r *mergeRig, run model.Run) { r.reports(run, results...) }
}

// reportOn is a result of kind that names pr and branch.
func reportOn(kind model.ResultKind, pr int, branch string) model.Result {
	return model.Result{Kind: kind, PR: pr, Branch: branch}
}

// see SCENARIOS SC-50, SC-51, SC-53
func TestScopeHolderResultNamesItsBranch(t *testing.T) {
	parallel(t)
	const other = "feat/other"
	own := headViews{prNumber: headBranch}
	for _, c := range []holderCase{
		{"SC-51_a_pr_on_the_branch_of_the_holder_widens", headBranch, own, says(donePR), ""},
		{"SC-53_a_pr_and_branch_of_the_holder_widen", headBranch, own,
			says(reportOn(model.ResultDonePR, prNumber, headBranch)), ""},
		{"SC-51_a_pr_on_a_foreign_head_is_unreadable", oldBranch, own, says(donePR), scope.RefusedUnreadable},
		{"SC-51_a_pr_whose_head_the_forge_does_not_answer_is_unreadable", headBranch, headViews{}, says(donePR),
			scope.RefusedUnreadable},
		{"SC-51_a_pr_of_a_fork_is_unreadable", headBranch, forkViews{own}, says(donePR), scope.RefusedUnreadable},
		{"SC-51_no_pr_reader_is_unreadable", headBranch, nil, says(donePR), scope.RefusedUnreadable},
		{"SC-53_a_pr_on_another_head_commit_is_unreadable", headBranch, movedViews{own}, says(donePR), scope.RefusedUnreadable},
		{"SC-53_a_done_pr_that_names_another_branch_is_unreadable", headBranch, own,
			says(reportOn(model.ResultDonePR, prNumber, other)), scope.RefusedUnreadable},
		{"SC-50_a_run_recorded_on_another_branch_is_unreadable", headBranch, own, func(r *mergeRig, _ model.Run) {
			r.sql(`UPDATE runs SET branch = '` + other + `' WHERE task_id = 'b1'`)
		}, scope.RefusedUnreadable},
	} {
		c.check(t)
	}

	t.Run("SC-51_a_pr_reported_while_the_diff_is_read_is_unreadable", func(t *testing.T) {
		var r *mergeRig
		r, run := prHolderRig(t, oldBranch, own, func() {
			err := r.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunResult(ctx, RunID("b1", 1), donePR)
			})
			if err != nil {
				t.Errorf("report done_pr: %v", err)
			}
		})
		r.askScope(run, []string{globFile})
		r.checkWeighed(scope.RefusedUnreadable)
	})
}

// see SCENARIOS SC-54
func TestScopeHolderReportStateSC54(t *testing.T) {
	parallel(t)
	const other = "feat/other"
	event := func(typ model.EventType, attrs model.Attrs) func(*mergeRig, model.Run) {
		return func(r *mergeRig, run model.Run) {
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "b1", RunID: run.ID,
					Detail: "noted", Attrs: attrs})
				return err
			})
		}
	}
	both := func(acts ...func(*mergeRig, model.Run)) func(*mergeRig, model.Run) {
		return func(r *mergeRig, run model.Run) {
			for _, act := range acts {
				act(r, run)
			}
		}
	}
	refused := event(model.EventProgress, model.Attrs{model.AttrDescriptionRefused: model.AttrTrue})
	dropped := event(model.EventProgress, model.Attrs{model.AttrReportDropped: model.AttrTrue})
	pushed := func(branch string) model.Result { return reportOn(model.ResultPushed, 0, branch) }
	own := headViews{prNumber: headBranch, otherPR: headBranch, otherPR + 1: oldBranch}
	for _, c := range []struct {
		name string
		act  func(*mergeRig, model.Run)
		rule scope.Refusal
	}{
		{"nothing_reported_widens", func(*mergeRig, model.Run) {}, ""},
		{"an_ordinary_progress_note_widens", event(model.EventProgress, nil), ""},
		{"a_dropped_second_late_push", says(donePR, pushed(headBranch), pushed(other)), scope.RefusedOtherTask},
		{"a_dropped_second_late_done_pr", says(donePR, reportOn(model.ResultDonePR, otherPR, ""),
			reportOn(model.ResultDonePR, otherPR+1, "")), scope.RefusedOtherTask},
		{"a_late_result_on_its_own_branch", says(donePR, pushed(headBranch)), scope.RefusedOtherTask},
		{"a_push_without_a_pr", says(pushed(headBranch)), scope.RefusedOtherTask},
		{"a_commit_without_a_pr", says(reportOn(model.ResultCommitted, 0, headBranch)), scope.RefusedOtherTask},
		{"a_blocked_run", func(r *mergeRig, run model.Run) { r.report(run, blockedOnKey) }, scope.RefusedOtherTask},
		{"a_second_accepted_result", both(says(donePR), event(model.EventResultReported, nil)), scope.RefusedOtherTask},
		{"a_done_pr_refused_for_its_description", refused, scope.RefusedOtherTask},
		{"a_done_pr_accepted_after_its_refusal", both(refused, says(donePR)), scope.RefusedOtherTask},
		{"a_dropped_report", both(says(donePR), dropped), scope.RefusedOtherTask},
		{"suppressed_progress_events_that_may_hide_a_drop", event(model.EventSuppressed,
			model.Attrs{model.AttrSuppressedType: string(model.EventProgress), model.AttrDropped: "1"}), scope.RefusedOtherTask},
		{"other_suppressed_events_widen", event(model.EventSuppressed,
			model.Attrs{model.AttrSuppressedType: string(model.EventQueueWaiting), model.AttrDropped: "1"}), ""},
		{"an_earlier_run", func(r *mergeRig, _ model.Run) { r.sql(earlierRun) }, scope.RefusedOtherTask},
	} {
		holderCase{"SC-54_" + c.name, headBranch, own, c.act, c.rule}.check(t)
	}
}

// see SCENARIOS SC-54
func TestCleanReportsRunStatesSC54(t *testing.T) {
	h := newHarness(t, testConfig())
	s := loopSched(t, h.st, h.clk)
	clean := []model.RunState{model.RunStarting, model.RunWorking, model.RunStalled, model.RunReported, model.RunSucceeded}
	for _, state := range []model.RunState{model.RunStarting, model.RunWorking, model.RunStalled, model.RunReported,
		model.RunSucceeded, model.RunFailed, model.RunTimedOut, model.RunRolledOver, model.RunCanceled} {
		t.Run("SC-54_a_run_that_is_"+string(state), func(t *testing.T) {
			got, err := s.cleanReports(t.Context(), "b1", []model.Run{{ID: RunID("b1", 1), State: state}})
			if want := slices.Contains(clean, state); err != nil || got != want {
				t.Errorf("cleanReports = %v, %v; want %v", got, err, want)
			}
		})
	}
	t.Run("SC-54_a_started_task_without_a_run", func(t *testing.T) {
		if got, err := s.cleanReports(t.Context(), "b1", nil); err != nil || got {
			t.Errorf("cleanReports = %v, %v; want false", got, err)
		}
	})
}

// earlierRun adds a succeeded run on the same branch before b1's.
const earlierRun = `INSERT INTO runs (id, task_id, number, slot, branch, token, fix_rounds, review_nudges, stalls,
	input_tokens, output_tokens, total_tokens, state, result, started_at, ended_at)
	SELECT 'b1-run-0', task_id, 0, slot, branch, 'earlier', 0, 0, 0, 0, 0, 0, '` + string(model.RunSucceeded) + `', '',
	started_at, started_at FROM runs WHERE task_id = 'b1'`

// prHolderRig is globRig with b1 on branch and holding configGlob, a gate that reads PR prNumber pending on
// headBranch, and views; onDiff, when set, runs during each diff read.
func prHolderRig(t *testing.T, branch string, views PRViews, onDiff func()) (*mergeRig, model.Run) {
	t.Helper()
	r, run := globRigOn(t, widenConfig(), []string{configGlob}, branch, func(r *mergeRig, w *diffBranchWork) {
		r.f.answer(pendingPR())
		if views != nil {
			r.prs = views
		}
		if onDiff != nil {
			r.branches = &readHook{diffBranchWork: w, hook: onDiff}
		}
	})
	return r, run
}

// checkWeighed checks that fanind refused a1's question by rule, or widened a1 by globFile for "".
func (r *mergeRig) checkWeighed(rule scope.Refusal) {
	r.t.Helper()
	if rule == "" {
		r.until(r.hasEvent("a1", model.EventScopeWidened))
		return
	}
	r.checkLeftOpen(rule)
	r.checkRule(rule)
}

// see SCENARIOS SC-51
func TestSameHoldersUnreadableSC51(t *testing.T) {
	parallel(t)
	t.Run("SC-51_a_second_read_of_the_holders_that_fails_is_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		s := loopSched(t, closedStore(t, h.clk), h.clk)
		_, err := s.sameHolders(t.Context(), h.cfg.Projects[0], "a1", []string{globFile}, nil, map[model.TaskID][]string{})
		if err == nil {
			t.Error("sameHolders = nil, want the store's error")
		}
	})
}
