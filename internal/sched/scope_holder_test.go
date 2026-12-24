package sched

import (
	"context"
	"errors"
	"log/slog"
	"maps"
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
	r.bw = &fakeBranchWork{rt: r.rt, changed: slices.Clone(plainFiles)}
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

// see SCENARIOS SC-51
func TestScopeHolderReportedPRSC51(t *testing.T) {
	// asked ends in the owner's hands for a foreign head and, as the rig gives a pending gate no waits, for an own one.
	asked := func(r *mergeRig, run model.Run) {
		r.reportPR(run, prNumber)
		r.until(r.taskIn("b1", model.TaskNeedsOwner))
		r.drained()
	}
	noAttrs := func(r *mergeRig) {
		r.sql(`UPDATE events SET attrs = '' WHERE detail = '` + string(model.ResultDonePR) + `'`)
	}
	event := func(r *mergeRig, ev model.Event) {
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, ev)
			return err
		})
	}
	own := headViews{prNumber: headBranch}
	cases := []struct {
		name string
		// branch is b1's; the gate reads PR prNumber on headBranch.
		branch string
		views  PRViews
		act    func(r *mergeRig, run model.Run)
		widens bool
	}{
		{"SC-51_a_pr_on_the_branch_of_the_holder_widens", headBranch, own, asked, true},
		{"SC-51_a_pr_on_a_foreign_head_is_unreadable", oldBranch, own, asked, false},
		{"SC-51_a_pr_whose_head_the_forge_does_not_answer_is_unreadable", headBranch, headViews{}, asked, false},
		{"SC-51_a_pr_of_a_fork_is_unreadable", headBranch, forkViews{own}, asked, false},
		{"SC-51_no_pr_reader_is_unreadable", headBranch, nil, asked, false},
		{"SC-51_a_foreign_pr_a_later_report_replaced_is_unreadable", oldBranch, own,
			func(r *mergeRig, run model.Run) {
				asked(r, run)
				r.report(run, blockedOnKey)
			}, false},
		{"SC-51_a_late_done_pr_on_another_head_is_unreadable", headBranch, headViews{prNumber: headBranch, otherPR: oldBranch},
			func(r *mergeRig, run model.Run) {
				asked(r, run)
				rep := report.New(r.st, r.clk, slog.New(slog.DiscardHandler))
				err := rep.Report(r.t.Context(), run.ID, string(run.Token), model.Result{Kind: model.ResultDonePR, PR: otherPR})
				if !errors.Is(err, report.ErrResultStands) {
					r.t.Fatalf("second report = %v, want %v", err, report.ErrResultStands)
				}
			}, false},
		{"SC-51_an_old_report_event_without_its_pr_takes_the_result_of_the_run", headBranch, own,
			func(r *mergeRig, run model.Run) {
				asked(r, run)
				noAttrs(r)
			}, true},
		{"SC-51_an_old_report_event_without_its_pr_that_was_replaced_is_unreadable", oldBranch, headViews{},
			func(r *mergeRig, run model.Run) {
				asked(r, run)
				r.report(run, blockedOnKey)
				noAttrs(r)
			}, false},
		{"SC-51_a_repeated_report_event_without_a_pr_widens", headBranch, own,
			func(r *mergeRig, run model.Run) {
				asked(r, run)
				event(r, model.Event{Type: model.EventResultReported, Project: projAlpha, TaskID: "b1", RunID: run.ID,
					Detail: string(model.ResultDonePR)})
			}, true},
		{"SC-51_a_done_pr_refused_for_its_description_is_unreadable", headBranch, own,
			func(r *mergeRig, run model.Run) {
				event(r, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "b1", RunID: run.ID,
					Detail: "refused", Attrs: model.Attrs{model.AttrDescriptionRefused: model.AttrTrue}})
			}, false},
		{"SC-51_a_done_pr_accepted_after_its_refusal_widens", headBranch, own,
			func(r *mergeRig, run model.Run) {
				event(r, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "b1", RunID: run.ID,
					Detail: "refused", Attrs: model.Attrs{model.AttrDescriptionRefused: model.AttrTrue}})
				asked(r, run)
			}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, run := prHolderRig(t, tc.branch, tc.views, nil)
			tc.act(r, r.run(RunID("b1", 1)))
			r.askScope(run, []string{globFile})
			r.checkWeighed(tc.widens)
		})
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
		r.checkWeighed(false)
	})
}

// see SCENARIOS SC-53
func TestScopeHolderNamedOnAnotherBranchSC53(t *testing.T) {
	const other = "feat/other"
	onOwn := func(kind model.ResultKind, pr int) model.Result {
		return model.Result{Kind: kind, PR: pr, Branch: headBranch}
	}
	named := func(kind model.ResultKind, pr int) model.Result {
		return model.Result{Kind: kind, PR: pr, Branch: other}
	}
	// say reports each result as the worker does; one after the first is kept as a late result.
	say := func(results ...model.Result) func(*mergeRig, model.Run) {
		return func(r *mergeRig, run model.Run) {
			rep := report.New(r.st, r.clk, slog.New(slog.DiscardHandler))
			for i, res := range results {
				err := rep.Report(r.t.Context(), run.ID, string(run.Token), res)
				if late := errors.Is(err, report.ErrResultStands); late != (i > 0) || err != nil && !late {
					r.t.Fatalf("report %d = %v", i, err)
				}
				r.drained()
			}
		}
	}
	own := headViews{prNumber: headBranch}
	cases := []struct {
		name   string
		branch string
		views  PRViews
		act    func(r *mergeRig, run model.Run)
		widens bool
	}{
		{"SC-53_every_name_agrees", headBranch, own, say(onOwn(model.ResultDonePR, prNumber), onOwn(model.ResultPushed, 0)), true},
		{"SC-53_a_push_to_another_branch_without_a_pr", headBranch, own, say(named(model.ResultPushed, 0)), false},
		{"SC-53_a_push_to_another_branch_after_a_done_pr", headBranch, own,
			say(donePR, named(model.ResultPushed, 0)), false},
		{"SC-53_a_push_kept_as_the_done_pr_of_the_known_pr", headBranch, own, say(named(model.ResultDonePR, prNumber)), false},
		{"SC-53_a_commit_on_another_branch", headBranch, own, say(named(model.ResultCommitted, 0)), false},
		{"SC-53_a_push_a_later_report_replaced", headBranch, own, func(r *mergeRig, run model.Run) {
			say(named(model.ResultPushed, 0))(r, run)
			r.report(run, blockedOnKey)
		}, false},
		{"SC-53_a_run_recorded_on_another_branch", headBranch, own, func(r *mergeRig, _ model.Run) {
			r.sql(`UPDATE runs SET branch = '` + other + `' WHERE task_id = 'b1'`)
		}, false},
		{"SC-53_a_local_branch_made_for_the_task", headBranch, own, func(r *mergeRig, run model.Run) {
			if err := r.st.RegisterResource(r.t.Context(), model.Resource{Kind: model.ResourceLocalBranch, Project: projAlpha,
				TaskID: "b1", RunID: run.ID, Locator: BranchLocator(r.cfg.Projects[0].Path, other)}); err != nil {
				r.t.Fatal(err)
			}
		}, false},
		{"SC-53_a_head_the_owner_was_asked_to_adopt", oldBranch, headViews{prNumber: oldBranch}, say(donePR), false},
		{"SC-53_a_pr_on_another_head_commit", headBranch, movedViews{own}, say(donePR), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, run := prHolderRig(t, tc.branch, tc.views, nil)
			b1 := r.run(RunID("b1", 1))
			r.sql(`UPDATE runs SET branch = '` + tc.branch + `' WHERE task_id = 'b1'`)
			tc.act(r, b1)
			r.askScope(run, []string{globFile})
			r.checkWeighed(tc.widens)
		})
	}
}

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

// reportPR reports done_pr for pr as run's worker does.
func (r *mergeRig) reportPR(run model.Run, pr int) {
	r.t.Helper()
	rep := report.New(r.st, r.clk, slog.New(slog.DiscardHandler))
	if err := rep.Report(r.t.Context(), run.ID, string(run.Token), model.Result{Kind: model.ResultDonePR, PR: pr}); err != nil {
		r.t.Fatalf("report done_pr #%d: %v", pr, err)
	}
}

// checkWeighed checks that fanind widened a1 by globFile, or refused its question as unreadable.
func (r *mergeRig) checkWeighed(widens bool) {
	r.t.Helper()
	if widens {
		r.until(r.hasEvent("a1", model.EventScopeWidened))
		return
	}
	r.checkLeftOpen(scope.RefusedUnreadable)
	r.checkRule(scope.RefusedUnreadable)
}

// see SCENARIOS SC-51, SC-53
func TestNamesOfSC53(t *testing.T) {
	const b = "feat/b"
	res := func(kind model.ResultKind, branch string, pr int) *model.Result {
		return &model.Result{Kind: kind, Branch: branch, PR: pr}
	}
	event := func(typ model.EventType, kind model.ResultKind, attrs model.Attrs) model.Event {
		return model.Event{Type: typ, RunID: "r1", Detail: string(kind), Attrs: attrs}
	}
	reported := func(kind model.ResultKind, attrs model.Attrs) model.Event {
		return event(model.EventResultReported, kind, attrs)
	}
	refused := model.Event{Type: model.EventProgress, RunID: "r1", Attrs: model.Attrs{model.AttrDescriptionRefused: model.AttrTrue}}
	branchAttr, prAttr := model.Attrs{model.AttrBranch: b}, model.Attrs{model.AttrPR: "42"}
	local := func(id model.TaskID) []model.Resource {
		return []model.Resource{{Kind: model.ResourceLocalBranch, TaskID: id, Locator: BranchLocator("/srv/alpha", b)}}
	}
	cases := []struct {
		name string
		task model.Task
		runs []model.Run
		evs  []model.Event
		open []model.Resource
		// branch and pr are the only names wanted; unknown is a report the store does not name.
		branch  string
		pr      int
		unknown bool
	}{
		{name: "SC-53_nothing_names_nothing"},
		{name: "SC-53_the_task", task: model.Task{Branch: b, PR: 42}, branch: b, pr: 42},
		{name: "SC-53_a_local_branch", open: local("b1"), branch: b},
		{name: "SC-53_a_local_branch_of_another_task", open: local("c1")},
		{name: "SC-53_an_earlier_run", runs: []model.Run{{ID: "r0", Branch: b}, {ID: "r1"}}, branch: b},
		{name: "SC-53_a_result", runs: []model.Run{{ID: "r1", Result: res(model.ResultDonePR, b, 42)}}, branch: b, pr: 42},
		{name: "SC-53_a_report_event", evs: []model.Event{reported(model.ResultPushed, branchAttr)}, branch: b},
		{name: "SC-53_a_late_report_event", evs: []model.Event{event(model.EventLateResult, model.ResultPushed, branchAttr)}, branch: b},
		{name: "SC-51_a_pr_of_a_report_event", evs: []model.Event{reported(model.ResultDonePR, prAttr)}, pr: 42},
		{name: "SC-53_an_adopt_question", evs: []model.Event{event(model.EventTaskState, "",
			model.Attrs{model.AttrAdoptBranch: b, model.AttrAdoptPR: "42"})}, branch: b, pr: 42},
		{name: "SC-53_an_old_push_event_is_the_result", runs: []model.Run{{ID: "r1", Result: res(model.ResultPushed, b, 0)}},
			evs: []model.Event{reported(model.ResultPushed, nil)}, branch: b},
		{name: "SC-53_an_old_push_event_of_a_replaced_result", runs: []model.Run{{ID: "r1", Result: res(model.ResultBlocked, "", 0)}},
			evs: []model.Event{reported(model.ResultPushed, nil)}, unknown: true},
		{name: "SC-51_an_old_done_pr_event_before_a_later_report", runs: []model.Run{{ID: "r1", Result: res(model.ResultDonePR, "", 42)}},
			evs: []model.Event{reported(model.ResultDonePR, nil), reported(model.ResultDonePR, prAttr)}, unknown: true},
		{name: "SC-51_a_repeated_event_without_a_name", evs: []model.Event{reported(model.ResultDonePR, prAttr),
			reported(model.ResultDonePR, nil)}, pr: 42},
		{name: "SC-51_a_refused_done_pr", evs: []model.Event{refused}, unknown: true},
		{name: "SC-51_a_refused_done_pr_and_a_push", evs: []model.Event{refused, reported(model.ResultPushed, branchAttr)}, unknown: true},
		{name: "SC-51_a_done_pr_after_its_refusal", evs: []model.Event{refused, reported(model.ResultDonePR, prAttr)}, pr: 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.task.ID = "b1"
			got, ok := namesOf(tc.task, tc.runs, tc.evs, tc.open)
			if ok == tc.unknown {
				t.Fatalf("namesOf ok = %v, want %v", ok, !tc.unknown)
			}
			if tc.unknown {
				return
			}
			var branches []string
			if tc.branch != "" {
				branches = []string{tc.branch}
			}
			var prs []int
			if tc.pr != 0 {
				prs = []int{tc.pr}
			}
			if d := cmp.Diff(branches, slices.Sorted(maps.Keys(got.branches))); d != "" {
				t.Errorf("branches (-want +got):\n%s", d)
			}
			if d := cmp.Diff(prs, slices.Sorted(maps.Keys(got.prs))); d != "" {
				t.Errorf("prs (-want +got):\n%s", d)
			}
		})
	}
}

// see SCENARIOS SC-51
func TestSameHoldersUnreadableSC51(t *testing.T) {
	t.Run("SC-51_a_second_read_of_the_holders_that_fails_is_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		s := loopSched(t, closedStore(t, h.clk), h.clk)
		_, err := s.sameHolders(t.Context(), h.cfg.Projects[0], "a1", []string{globFile}, nil, map[model.TaskID][]string{})
		if err == nil {
			t.Error("sameHolders = nil, want the store's error")
		}
	})
}
