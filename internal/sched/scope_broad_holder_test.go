package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/scope"
)

const (
	testdataGlob = "cmd/**/testdata/**"
	configGlob   = "config/**"
	cmdGoGlob    = "cmd/fanin/*.go"
)

// broadFiles are exact files under the broad globs queued tasks hold.
var broadFiles = []string{"config/schema/settings.schema.json", "cmd/fanin/testdata/config-effective-alpha.json.golden"}

// broadHolderRig starts the high-priority a1 holding widenBase while q1, q2 and q3 hold broad globs over
// broadFiles and wait, queued without a run, on the paused z1; hold changes q1 before it is added.
func broadHolderRig(t *testing.T, hold func(*model.Task)) (*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, widenConfig(), nil)
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, changed: slices.Clone(broadFiles)}
	r.branches = r.bw
	r.start()
	z := ownerTask("z1")
	z.State = model.TaskPaused
	r.addTask(z)
	for id, globs := range map[model.TaskID][]string{"q1": {testdataGlob}, "q2": {configGlob}, "q3": {cmdGoGlob}} {
		q := ownerTask(id)
		q.AllowedPaths = globs
		q.After = []model.TaskID{"z1"}
		if id == "q1" && hold != nil {
			hold(&q)
		}
		r.addTask(q)
	}
	a := ownerTask("a1")
	a.AllowedPaths = widenBase
	a.Priority = model.PriorityHigh
	r.addTask(a)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// see SCENARIOS SC-31
func TestScopeWidenOverBroadQueuedHolders(t *testing.T) {
	t.Run("SC-31_a_recommended_widen_over_queued_broad_globs_is_answered_by_fanin", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		r.askRecScope(r.questions.(*owner.Service), run, broadFiles, 0)
		r.drained()
		a1 := r.task("a1")
		if a1.State != model.TaskRunning || a1.SupersededBy != "" {
			t.Errorf("a1 %s superseded by %q, want running and not replaced", a1.State, a1.SupersededBy)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), broadFiles...), a1.AllowedPaths); d != "" {
			t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
		}
		if _, err := r.st.OpenTaskQuestion(t.Context(), "a1"); err == nil {
			t.Error("a1 has an open question, want none")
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
		if len(ds) != 1 || ds[0].TaskID != "a1" || ds[0].DecidedBy != model.ActorFanind {
			t.Errorf("decisions %+v, want one by fanind on a1", ds)
		}
		for _, id := range []model.TaskID{"q1", "q2"} {
			if got := r.task(id); !slices.Contains(got.After, "a1") || got.State != model.TaskQueued {
				t.Errorf("%s %s after %v, want queued behind a1", id, got.State, got.After)
			}
		}
		if d := cmp.Diff([]model.TaskID{"z1"}, r.task("q3").After); d != "" {
			t.Errorf("q3 after (-want +got), want no wait: %s holds none of the files:\n%s", cmdGoGlob, d)
		}
	})

	t.Run("SC-31_a_blocked_push_over_queued_broad_globs_widens_and_nudges_on", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: broadFiles})
		r.drained()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
		if _, err := r.st.OpenTaskQuestion(t.Context(), "a1"); err == nil {
			t.Error("a1 has an open question, want none")
		}
	})

	for name, hold := range map[string]func(*model.Task){
		"SC-31_a_holder_with_a_pushed_branch_keeps_the_owner_question": func(q *model.Task) { q.Branch = "feat/q1" },
		"SC-31_a_holder_with_a_pr_keeps_the_owner_question":            func(q *model.Task) { q.PR = 7 },
	} {
		t.Run(name, func(t *testing.T) {
			r, run := broadHolderRig(t, hold)
			r.askRecScope(r.questions.(*owner.Service), run, broadFiles, 0)
			q := r.openScopeQuestion()
			if q.Answer != "" {
				t.Errorf("question answered %q by %s, want it open for the owner", q.Answer, q.AnsweredBy)
			}
			if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
				t.Errorf("scope_widened %q, want none", got)
			}
			if got := r.task("a1"); got.State == model.TaskCanceled {
				t.Error("a1 canceled, want the high-priority task kept")
			}
		})
	}

	t.Run("SC-31_a_running_holder_keeps_the_owner_question", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		b := ownerTask("b1")
		b.AllowedPaths = []string{testdataGlob}
		r.addTask(b)
		r.until(r.runIn(RunID("b1", 1), model.RunWorking))
		r.askRecScope(r.questions.(*owner.Service), run, broadFiles, 0)
		if q := r.openScopeQuestion(); q.Answer != "" {
			t.Errorf("question answered %q, want it open for the owner", q.Answer)
		}
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
	})

	t.Run("SC-31_a_protected_path_keeps_the_owner_question_and_names_it", func(t *testing.T) {
		r, run := broadHolderRig(t, nil)
		r.askRecScope(r.questions.(*owner.Service), run, append(slices.Clone(broadFiles), "Makefile"), 0)
		q := r.openScopeQuestion()
		if q.Answer != "" || !strings.Contains(q.Question, "protected: Makefile") {
			t.Errorf("question %+v, want it open naming the protected Makefile", q)
		}
	})
}

// globFile is an exact file of the base that b1 covers only by configGlob.
const globFile = "config/schema/settings.schema.json"

var errDiff = errors.New("git diff: exit 128")

// diffBranchWork is a baseBranchWork that answers BranchFiles with diff or diffErr.
type diffBranchWork struct {
	*baseBranchWork
	diff    []string
	diffErr error
	// branch is the one of the last read.
	branch string
}

func (d *diffBranchWork) BranchFiles(_ context.Context, _ config.Project, _, branch string) (BranchDiff, error) {
	offLoop("BranchWork.BranchFiles")
	d.branch = branch
	return BranchDiff{Files: d.diff, Pushed: pushedHead}, d.diffErr
}

// globRig starts b1 holding held, then the high-priority a1, which no replacement takes; edit changes the readers.
func globRig(t *testing.T, cfg config.Config, held []string, edit func(*mergeRig, *diffBranchWork)) (*mergeRig, model.Run) {
	t.Helper()
	return globRigOn(t, cfg, held, "", edit)
}

// globRigOn is globRig with b1 started on branch, when set.
func globRigOn(t *testing.T, cfg config.Config, held []string, branch string, edit func(*mergeRig, *diffBranchWork)) (
	*mergeRig, model.Run) {
	t.Helper()
	r, _ := widenRig(t, cfg, nil)
	r.withOwner()
	r.bw = &fakeBranchWork{rt: r.rt, changed: []string{globFile}}
	work := &diffBranchWork{baseBranchWork: &baseBranchWork{fakeBranchWork: r.bw}}
	r.branches = work
	r.clashes = &fakeClashes{base: []string{globFile, companionScope}}
	if edit != nil {
		edit(r, work)
	}
	r.start()
	b := withPaths("b1", held...)
	b.Branch = branch
	r.addTask(b)
	r.until(r.runIn(RunID("b1", 1), model.RunWorking))
	a := withPaths("a1", widenBase...)
	a.Priority = model.PriorityHigh
	r.addTask(a)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	return r, r.run(RunID("a1", 1))
}

// checkRule checks that the refusal of a1's open question is recorded once, with rule on the event.
func (r *mergeRig) checkRule(rule scope.Refusal) {
	r.t.Helper()
	q := r.openScopeQuestion()
	evs := r.fullEvents("a1", model.EventAutoRefused)
	if len(evs) != 1 || evs[0].RunID != q.RunID {
		r.t.Fatalf("auto_refused = %+v, want one of run %s", evs, q.RunID)
	}
	want := model.Attrs{model.AttrRule: string(rule), model.AttrQuestion: q.ID}
	if d := cmp.Diff(want, evs[0].Attrs); d != "" {
		r.t.Errorf("auto_refused attrs (-want +got):\n%s", d)
	}
}

// see SCENARIOS SC-41
func TestScopeGlobOfStartedHolderSC41(t *testing.T) {
	t.Run("SC-41_a_started_glob_holder_without_a_change_to_the_file_lets_fanind_widen_and_answer", func(t *testing.T) {
		r, run := globRig(t, widenConfig(), []string{configGlob}, func(_ *mergeRig, w *diffBranchWork) {
			w.diff = []string{"config/other.yaml"}
		})
		r.askScope(run, []string{globFile})
		r.drained()
		if d := cmp.Diff(append(slices.Clone(widenBase), globFile), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("a1 allowed_paths (-want +got):\n%s", d)
		}
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != model.ScopeWiden || qs[0].AnsweredBy != model.AnsweredByFanin {
			t.Errorf("questions %+v, want one answered %q by %s", qs, model.ScopeWiden, model.AnsweredByFanin)
		}
		if b := r.task("b1"); len(b.After) != 0 || !slices.Equal(b.AllowedPaths, []string{configGlob}) {
			t.Errorf("b1 after %v, allowed_paths %v; want it unchanged", b.After, b.AllowedPaths)
		}
		if got := r.events("a1", model.EventAutoRefused); len(got) != 0 {
			t.Errorf("auto_refused %q, want none", got)
		}
	})
	t.Run("SC-47_the_diff_is_read_of_the_branch_of_the_holder", func(t *testing.T) {
		var work *diffBranchWork
		r, run := globRigOn(t, widenConfig(), []string{configGlob}, branchB,
			func(_ *mergeRig, w *diffBranchWork) { work = w })
		r.sql(`UPDATE runs SET branch = '` + branchB + `' WHERE task_id = 'b1'`)
		r.askScope(run, []string{globFile})
		r.drained()
		if work.branch != branchB {
			t.Errorf("diff read of %q, want the holder's branch %q", work.branch, branchB)
		}
	})
	t.Run("SC-41_a_refused_push_over_a_started_glob_is_widened_and_the_worker_nudged", func(t *testing.T) {
		r, run := globRig(t, widenConfig(), []string{configGlob}, nil)
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: pushRefusedText,
			WidenPaths: []string{globFile}})
		if got := r.nudgedWith(run, 1); !strings.Contains(got, globFile) {
			t.Errorf("nudge = %q, want it to name %s", got, globFile)
		}
	})
}

// see SCENARIOS SC-42, SC-43, SC-44, SC-45
func TestScopeStartedHolderRefusals(t *testing.T) {
	ownerPaths := widenConfig()
	ownerPaths.Projects[0].Gate.OwnerPathsFile = ownerList
	serial := func(parallel string) config.Config {
		cfg := widenConfig()
		cfg.Projects[0].Serial, cfg.Projects[0].SerialParallel = true, parallel
		return cfg
	}
	cases := []struct {
		name string
		cfg  config.Config
		held string
		ask  string
		edit func(*mergeRig, *diffBranchWork)
		rule scope.Refusal
	}{
		{"SC-42_a_holder_whose_branch_changed_the_file", widenConfig(), configGlob, globFile,
			func(_ *mergeRig, w *diffBranchWork) { w.diff = []string{globFile} }, scope.RefusedOtherTask},
		{"SC-52_an_escaped_bracket_in_the_name_of_a_changed_file", widenConfig(), configGlob, `config/x\].yaml`,
			func(_ *mergeRig, w *diffBranchWork) { w.diff = []string{"config/x].yaml"} }, scope.RefusedOtherTask},
		{"SC-43_a_holder_whose_entry_names_the_file", widenConfig(), globFile, globFile, nil, scope.RefusedOtherTask},
		{"SC-44_a_holder_whose_diff_cannot_be_read", widenConfig(), configGlob, globFile,
			func(_ *mergeRig, w *diffBranchWork) { w.diffErr = errDiff }, scope.RefusedUnreadable},
		{"SC-44_no_reader_for_the_diff", widenConfig(), configGlob, globFile,
			func(r *mergeRig, w *diffBranchWork) { r.branches = w.baseBranchWork }, scope.RefusedUnreadable},
		{"SC-45_a_protected_path_under_the_glob", widenConfig(), "**", "Makefile", nil, scope.RefusedProtected},
		{"SC-45_a_path_on_the_owner_path_list", ownerPaths, configGlob, globFile,
			func(_ *mergeRig, w *diffBranchWork) { w.body = "config/\n" }, scope.RefusedOwnerPath},
		{"SC-41_a_glob_request_keeps_the_overlap_rule", widenConfig(), configGlob, "config/schema/", nil,
			scope.RefusedOtherTask},
		{"SC-41_a_disjoint_serial_project_keeps_its_refusal", serial(config.SerialParallelDisjoint), configGlob,
			globFile, nil, scope.RefusedSerialHolder},
		{"SC-41_an_optimistic_serial_project_keeps_its_refusal", serial(config.SerialParallelOptimistic), configGlob,
			globFile, nil, scope.RefusedSerialHolder},
	}
	for _, tc := range cases {
		t.Run(tc.name+"_leaves_the_question_to_the_owner", func(t *testing.T) {
			r, run := globRig(t, tc.cfg, []string{tc.held}, tc.edit)
			r.askScope(run, []string{tc.ask})
			r.checkLeftOpen(tc.rule)
			r.checkRule(tc.rule)
		})
	}
}

// see SCENARIOS SC-50
func TestScopeHolderOnAnotherRecordedBranchSC50(t *testing.T) {
	for name, stmt := range map[string]string{
		"SC-50_a_pr_head_that_is_not_the_branch_of_the_worktree": `UPDATE runs SET branch = 'feat/pr-head' WHERE task_id = 'b1'`,
		"SC-50_a_pr_head_an_earlier_run_recorded": `INSERT INTO runs (id, task_id, number, slot, branch, token, fix_rounds,
			review_nudges, stalls, input_tokens, output_tokens, total_tokens, state, result, started_at, ended_at)
			SELECT 'b1-run-0', task_id, 0, slot, 'feat/pr-head', 'earlier', 0, 0, 0, 0, 0, 0, '` + string(model.RunFailed) + `', '',
			started_at, started_at FROM runs WHERE task_id = 'b1'`,
	} {
		t.Run(name+"_leaves_the_question_to_the_owner", func(t *testing.T) {
			r, run := globRig(t, widenConfig(), []string{configGlob}, nil)
			r.sql(stmt)
			r.askScope(run, []string{globFile})
			r.checkLeftOpen(scope.RefusedUnreadable)
			r.checkRule(scope.RefusedUnreadable)
		})
	}
}

// see SCENARIOS SC-46
func TestScopeRefusalRecordedSC46(t *testing.T) {
	t.Run("SC-46_the_owner's_answer_carries_the_rule_of_the_refusal", func(t *testing.T) {
		r, run := globRig(t, widenConfig(), []string{globFile}, nil)
		r.askScope(run, []string{globFile})
		r.checkRule(scope.RefusedOtherTask)
		answer(t, r.questions.(*owner.Service), "a1", r.openScopeQuestion(), "1")
		evs := r.fullEvents("a1", model.EventQuestionAnswered)
		if len(evs) != 1 || evs[0].Attrs[model.AttrRule] != string(scope.RefusedOtherTask) {
			t.Errorf("question_answered = %+v, want one with rule %q", evs, scope.RefusedOtherTask)
		}
	})
	t.Run("SC-46_an_unwritable_refusal_is_an_error", func(t *testing.T) {
		h := newHarness(t, testConfig())
		s := loopSched(t, closedStore(t, h.clk), h.clk)
		w := widening{question: &model.OwnerQuestion{ID: "q1", TaskID: "a1"},
			done: func(context.Context, scope.Refusal) error { return nil }}
		err := s.widenRefused(t.Context(), s.d.Config.Projects[0], model.Run{TaskID: "a1"}, w, scope.RefusedProtected)
		if err == nil {
			t.Error("widenRefused = nil, want the store's error")
		}
	})
}

// see SCENARIOS SC-44
func TestHolderTreesUnreadableSC44(t *testing.T) {
	for name, query := range map[string]string{
		"SC-44_unreadable_tasks_are_an_error":     "FROM tasks",
		"SC-44_unreadable_runs_are_an_error":      "FROM runs WHERE task_id",
		"SC-44_unreadable_worktrees_are_an_error": "FROM resources",
		"SC-51_unreadable_reports_are_an_error":   "FROM events e WHERE e.task_id",
	} {
		t.Run(name, func(t *testing.T) {
			h, q := queryFaulted(t, testConfig())
			h.start()
			b := withPaths("b1", configGlob)
			b.State, b.Branch = model.TaskPaused, branchB
			h.addTask(b)
			err := h.failedOn(q, query, 0, func(ctx context.Context) error {
				return h.s.startCompanions(ctx, h.cfg.Projects[0], model.Run{TaskID: "a1"}, widening{files: []string{globFile}})
			})
			if !errors.Is(err, errStoreFault) {
				t.Errorf("startCompanions = %v, want the store fault", err)
			}
		})
	}
}

// see SCENARIOS SC-41, SC-44, SC-47, SC-48
func TestGitBranchFiles(t *testing.T) {
	const tree, branch = "/srv/tree", "feat/b1"
	p := testConfig().Projects[0]
	git := func(args ...string) []string { return append([]string{gitBin, "-C", tree}, args...) }
	head := git("symbolic-ref", "--short", "HEAD")
	merge, rebase := git("rev-parse", "-q", "--verify", "MERGE_HEAD"), git("rev-parse", "-q", "--verify", "REBASE_HEAD")
	baseRef, branchRef := "refs/heads/"+p.Base, "refs/heads/"+branch
	heads := git("ls-remote", "origin", baseRef, branchRef)
	fetch := git("fetch", "-q", "--no-tags", "--no-write-fetch-head", "--refmap=", "origin", baseRef)
	fetchBoth := append(slices.Clone(fetch), branchRef)
	diffOf := func(tip string) []string { return git("diff", "--name-only", "--no-renames", "-z", "b0..."+tip, "--") }
	diff := diffOf(branchRef)
	unpushed := testutil.Reply{Stdout: "b0\t" + baseRef + "\n"}
	pushed := testutil.Reply{Stdout: "b0\t" + baseRef + "\nc1\t" + branchRef + "\n"}
	on, absent := testutil.Reply{Stdout: branch + "\n"}, testutil.Reply{Err: &runtime.ExitError{Code: 1}}
	broken := testutil.Reply{Err: errDiff}

	t.Run("SC-41_the_files_of_the_branch_past_the_base_are_listed_verbatim", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(head, on)
		r.Expect(merge, absent)
		r.Expect(rebase, absent)
		r.Expect(heads, unpushed)
		r.Expect(fetch, testutil.Reply{})
		r.Expect(diff, testutil.Reply{Stdout: "api.go\x00docs/\u00fc b.md\x00"})
		got, err := GitBranchWork{Runner: r}.BranchFiles(t.Context(), p, tree, branch)
		if d := cmp.Diff([]string{"api.go", "docs/\u00fc b.md"}, got.Files); err != nil || d != "" {
			t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
		}
	})
	t.Run("SC-48_the_files_of_the_local_and_the_pushed_head_are_joined", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(head, on)
		r.Expect(merge, absent)
		r.Expect(rebase, absent)
		r.Expect(heads, pushed)
		r.Expect(fetchBoth, testutil.Reply{})
		r.Expect(diff, testutil.Reply{Stdout: "both.go\x00local.go\x00"})
		r.Expect(diffOf("c1"), testutil.Reply{Stdout: "ahead.go\x00both.go\x00"})
		got, err := GitBranchWork{Runner: r}.BranchFiles(t.Context(), p, tree, branch)
		if d := cmp.Diff(BranchDiff{Files: []string{"ahead.go", "both.go", "local.go"}, Pushed: "c1"}, got); err != nil || d != "" {
			t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
		}
	})
	type step struct {
		argv  []string
		reply testutil.Reply
	}
	rest := []step{{head, on}, {merge, absent}, {rebase, absent}}
	t.Run("SC-48_a_base_origin_does_not_have_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		for _, st := range append(slices.Clone(rest), step{heads, testutil.Reply{}}) {
			r.Expect(st.argv, st.reply)
		}
		if got, err := (GitBranchWork{Runner: r}).BranchFiles(t.Context(), p, tree, branch); err == nil {
			t.Errorf("BranchFiles = %q, want an error", got)
		}
	})
	for _, tc := range []struct {
		name   string
		branch string
		steps  []step
		want   error
	}{
		{"SC-47_a_holder_without_a_branch", "", nil, ErrNoBranch},
		{"SC-47_a_head_git_cannot_name", branch, []step{{head, broken}}, errDiff},
		{"SC-47_another_branch_checked_out", branch, []step{{head, testutil.Reply{Stdout: "main\n"}}}, errHolderBusy},
		{"SC-47_a_merge_in_progress", branch, []step{{head, on}, {merge, testutil.Reply{Stdout: "abc\n"}}}, errHolderBusy},
		{"SC-47_a_rebase_in_progress", branch,
			[]step{{head, on}, {merge, absent}, {rebase, testutil.Reply{Stdout: "abc\n"}}}, errHolderBusy},
		{"SC-47_an_unreadable_merge_state", branch, []step{{head, on}, {merge, broken}}, errDiff},
		{"SC-44_a_failed_diff", branch, append(slices.Clone(rest), step{heads, unpushed}, step{fetch, testutil.Reply{}}, step{diff, broken}), errDiff},
		{"SC-48_unreadable_heads_on_origin", branch, append(slices.Clone(rest), step{heads, broken}), errDiff},
		{"SC-48_a_failed_fetch", branch, append(slices.Clone(rest), step{heads, pushed}, step{fetchBoth, broken}), errDiff},
	} {
		t.Run(tc.name+"_is_an_error", func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			for _, st := range tc.steps {
				r.Expect(st.argv, st.reply)
			}
			if _, err := (GitBranchWork{Runner: r}).BranchFiles(t.Context(), p, tree, tc.branch); !errors.Is(err, tc.want) {
				t.Errorf("BranchFiles = %v, want %v", err, tc.want)
			}
		})
	}
}

// mirroredRunner is a RecordingRunner of a host whose origin is read at mirror, or an origin that cannot be named.
type mirroredRunner struct {
	*testutil.RecordingRunner
	mirror string
	err    error
}

func (m mirroredRunner) OriginOf(context.Context, string) (string, runtime.Runner, error) {
	return m.mirror, m.RecordingRunner, m.err
}

// see SCENARIOS SC-49
func TestGitBranchFilesReadsOriginInAMirrorSC49(t *testing.T) {
	const tree, mirror, branch = "/srv/tree", "/srv/mirror.git", "feat/b1"
	p := testConfig().Projects[0]
	baseRef, branchRef := "refs/heads/"+p.Base, "refs/heads/"+branch
	at := func(dir string, args ...string) []string { return append([]string{gitBin, "-C", dir}, args...) }
	diff := func(dir, from, to string) []string {
		return at(dir, "diff", "--name-only", "--no-renames", "-z", from+"..."+to, "--")
	}
	rest := func(t *testing.T) *testutil.RecordingRunner {
		r := testutil.NewRecordingRunner(t)
		r.Expect(at(tree, "symbolic-ref", "--short", "HEAD"), testutil.Reply{Stdout: branch + "\n"})
		for _, ref := range []string{"MERGE_HEAD", "REBASE_HEAD"} {
			r.Expect(at(tree, "rev-parse", "-q", "--verify", ref), testutil.Reply{Err: &runtime.ExitError{Code: 1}})
		}
		return r
	}
	for name, local := range map[string]testutil.Reply{
		"SC-49_the_files_of_the_mirror_and_the_host_are_joined": {Stdout: "local.go\x00"},
		"SC-49_a_host_without_the_base_ref_is_an_error":         {Err: errDiff},
	} {
		t.Run(name, func(t *testing.T) {
			r := rest(t)
			r.Expect(at(mirror, "ls-remote", "origin", baseRef, branchRef),
				testutil.Reply{Stdout: "b0\t" + baseRef + "\nc1\t" + branchRef + "\n"})
			r.Expect(at(mirror, "fetch", "-q", "--no-tags", "--no-write-fetch-head", "--refmap=", "origin", baseRef, branchRef),
				testutil.Reply{})
			r.Expect(diff(tree, "refs/remotes/origin/"+p.Base, branchRef), local)
			if local.Err == nil {
				r.Expect(diff(mirror, "b0", "c1"), testutil.Reply{Stdout: "ahead.go\x00"})
			}
			got, err := GitBranchWork{Runner: mirroredRunner{RecordingRunner: r, mirror: mirror}}.BranchFiles(t.Context(), p, tree, branch)
			if local.Err != nil {
				if !errors.Is(err, local.Err) {
					t.Errorf("BranchFiles = %q, %v; want %v", got, err, local.Err)
				}
				return
			}
			if d := cmp.Diff([]string{"ahead.go", "local.go"}, got.Files); err != nil || d != "" {
				t.Errorf("BranchFiles: %v (-want +got):\n%s", err, d)
			}
		})
	}
	t.Run("SC-49_an_origin_that_cannot_be_named_is_an_error", func(t *testing.T) {
		r := mirroredRunner{RecordingRunner: rest(t), err: errDiff}
		if got, err := (GitBranchWork{Runner: r}).BranchFiles(t.Context(), p, tree, branch); !errors.Is(err, errDiff) {
			t.Errorf("BranchFiles = %q, %v; want %v", got, err, errDiff)
		}
	})
}
