package sched

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	scopeDir        = "internal/scope/"
	readmeFile      = "README.md"
	pushRefusedText = "push refused: outside allowed_paths"
)

var (
	widenBase  = []string{scopeDir}
	plainFiles = []string{"docs/note.md", readmeFile}
)

// widenConfig is mergeConfig with scope_auto_widen on, as its schema default sets it.
func widenConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].ScopeAutoWiden = true
	return cfg
}

// widenRig is a PR rig whose forge lists files on every PR and whose fanin/scope is green once each of them is
// allowed.
func widenRig(t *testing.T, cfg config.Config, files []string) (*mergeRig, *fakeScopes) {
	t.Helper()
	r := prRig(t, cfg)
	r.f.files = files
	sc := newFakeScopes()
	sc.stateFor = func(allowed []string) forge.StatusState {
		if len(scope.Outside(allowed, files)) == 0 {
			return forge.StatusSuccess
		}
		return forge.StatusFailure
	}
	r.scopes = sc
	return r, sc
}

// drained steps the loop until it waits settled: the events the loop appended itself are read too, and no background
// goroutine is left. It wakes the loop by a post, not by a marker: past the event budget the store drops a marker, and
// a transition that changes no row wakes nobody (SCENARIOS SQ-22, SQ-50).
func (r *mergeRig) drained() {
	r.t.Helper()
	for range untilSteps {
		r.onLoop(func(context.Context) {})
		if r.last.Load().settled() {
			return
		}
	}
	r.t.Fatalf("%s: the loop never settled in %d steps; loop at its latest wait: %s", r.t.Name(), untilSteps, r.last.Load())
}

// fullEvents lists the task's events of typ with their actor.
func (r *mergeRig) fullEvents(id model.TaskID, typ model.EventType) []model.Event {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return slices.DeleteFunc(evs, func(ev model.Event) bool { return ev.Type != typ })
}

// scopeQuestion waits for the task's open scope question.
func (r *mergeRig) scopeQuestion(id model.TaskID) model.OwnerQuestion {
	r.t.Helper()
	var q model.OwnerQuestion
	r.until(func() bool {
		var err error
		q, err = r.st.OpenTaskQuestion(r.t.Context(), id)
		return err == nil && q.Kind == model.QuestionScope
	})
	return q
}

// checkRefused checks that fanind left the scope as it was and raised exactly one scope question naming files
// and rule.
func (r *mergeRig) checkRefused(id model.TaskID, files []string, rule scope.Refusal) model.OwnerQuestion {
	r.t.Helper()
	return r.checkRefusedFrom(id, widenBase, files, rule)
}

// checkRefusedFrom is checkRefused for a task whose allowed_paths are base.
func (r *mergeRig) checkRefusedFrom(id model.TaskID, base, files []string, rule scope.Refusal) model.OwnerQuestion {
	r.t.Helper()
	q := r.scopeQuestion(id)
	r.drained()
	if d := cmp.Diff(files, q.WidenPaths); d != "" {
		r.t.Errorf("widen_paths (-want +got):\n%s", d)
	}
	if !strings.Contains(q.Question, string(rule)) {
		r.t.Errorf("question %q, want it to name the rule %q", q.Question, rule)
	}
	for _, f := range files {
		if !strings.Contains(q.Question, f) {
			r.t.Errorf("question %q, want it to name %s", q.Question, f)
		}
	}
	if got := r.events(id, model.EventQuestionAsked); len(got) != 1 {
		r.t.Errorf("questions asked %q, want exactly one", got)
	}
	if got := r.events(id, model.EventScopeWidened); len(got) != 0 {
		r.t.Errorf("scope_widened %q, want none", got)
	}
	if d := cmp.Diff(base, r.task(id).AllowedPaths); d != "" {
		r.t.Errorf("allowed_paths (-want +got):\n%s", d)
	}
	return q
}

// see SCENARIOS SC-4
func TestScopeAutoWiden(t *testing.T) {
	parallel(t)
	t.Run("SC-4_a_red_scope_on_two_plain_files_is_widened_by_fanind_and_the_gate_goes_on", func(t *testing.T) {
		r, sc := widenRig(t, widenConfig(), plainFiles)
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		head := greenPR().HeadSHA
		want := []scopeCall{{PR: prNumber, Head: head, Allowed: widenBase},
			{PR: prNumber, Head: head, Allowed: append(slices.Clone(widenBase), plainFiles...)}}
		if d := cmp.Diff(want, sc.posted()); d != "" {
			t.Errorf("scope posts (-want +got):\n%s", d)
		}
		widened := r.fullEvents("a1", model.EventScopeWidened)
		if len(widened) != 1 || widened[0].Actor != model.ActorFanind ||
			!strings.Contains(widened[0].Detail, strings.Join(plainFiles, ", ")) {
			t.Errorf("scope_widened = %+v, want one by %s naming %v", widened, model.ActorFanind, plainFiles)
		}
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 1 || ds[0].TaskID != "a1" || ds[0].DecidedBy != model.ActorFanind {
			t.Errorf("decisions = %+v, want one on a1 taken by %s", ds, model.ActorFanind)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges %q, want none", got)
		}
		if got := len(r.runs("a1")); got != 1 {
			t.Errorf("runs = %d, want 1 (no spawn)", got)
		}
	})
}

// see SCENARIOS SC-5
func TestScopeAutoWidenRefused(t *testing.T) {
	parallel(t)
	many := make([]string, scope.MaxSelfWidened+1)
	for i := range many {
		many[i] = "docs/n" + strconv.Itoa(i) + ".md"
	}
	cases := []struct {
		name  string
		files []string
		cfg   func(c *config.Config)
		other []string
		rule  scope.Refusal
	}{
		{name: "SC-5_a_guard_path", files: plainFiles, rule: scope.RefusedGuard,
			cfg: func(c *config.Config) { c.Projects[0].Quality = &config.Quality{GuardPaths: []string{"docs/**"}} }},
		{name: "SC-5_a_workflow_file", files: []string{".github/workflows/ci.yml"}, rule: scope.RefusedWorkflow},
		{name: "SC-5_a_glob", files: []string{"docs/*.md"}, rule: scope.RefusedNotFile},
		{name: "SC-5_a_file_in_another_open_task's_scope", files: plainFiles, other: []string{readmeFile},
			rule: scope.RefusedOtherTask},
		{name: "SC-5_over_the_self-widened_cap", files: many, rule: scope.RefusedSelfCap},
		{name: "SC-5_switched_off", files: plainFiles, rule: scope.RefusedOff,
			cfg: func(c *config.Config) { c.Projects[0].ScopeAutoWiden = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := widenConfig()
			if tc.cfg != nil {
				tc.cfg(&cfg)
			}
			r, sc := widenRig(t, cfg, tc.files)
			r.withOwner()
			r.start()
			run := r.startScoped("a1", widenBase)
			if tc.other != nil {
				b := ownerTask("b1")
				b.AllowedPaths = tc.other
				b.After = []model.TaskID{"a1"}
				b.State = model.TaskPaused // a queued holder that never started yields instead (SC-29)
				r.addTask(b)
			}
			r.report(run, donePR)
			r.checkRefused("a1", tc.files, tc.rule)
			if got := len(sc.posted()); got != 1 {
				t.Errorf("scope posts = %d, want 1", got)
			}
			if got := r.task("a1").State; got != model.TaskNeedsOwner {
				t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
			}
		})
	}
}

// guardConfig is widenConfig with docs/** as a guard path.
func guardConfig() config.Config {
	cfg := widenConfig()
	cfg.Projects[0].Quality = &config.Quality{GuardPaths: []string{"docs/**"}}
	return cfg
}

// see SCENARIOS SC-6
func TestScopeQuestionAnswer(t *testing.T) {
	parallel(t)
	t.Run("SC-6_widen_applies_the_paths_reposts_and_the_gate_goes_on_without_a_second_question", func(t *testing.T) {
		r, sc := widenRig(t, guardConfig(), plainFiles)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		q := r.checkRefused("a1", plainFiles, scope.RefusedGuard)
		answer(t, svc, "a1", q, "1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := len(sc.posted()); got != 2 {
			t.Errorf("scope posts = %d, want 2", got)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions asked %q, want one", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges %q, want none", got)
		}
	})

	t.Run("SC-6_leave_as_is_changes_nothing_and_records_the_answer", func(t *testing.T) {
		r, sc := widenRig(t, guardConfig(), plainFiles)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.report(run, donePR)
		q := r.checkRefused("a1", plainFiles, scope.RefusedGuard)
		answer(t, svc, "a1", q, "2")
		if got := r.nudgedWith(run, 1); !strings.Contains(got, scope.Context) {
			t.Errorf("nudge = %q, want the red %s", got, scope.Context)
		}
		r.drained()
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
		answered := r.events("a1", model.EventQuestionAnswered)
		if len(answered) != 1 || !strings.Contains(answered[0], model.ScopeLeave) {
			t.Errorf("answers %q, want one with %q", answered, model.ScopeLeave)
		}
		if d := cmp.Diff(widenBase, r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := len(sc.posted()); got != 1 {
			t.Errorf("scope posts = %d, want 1", got)
		}
	})
}

// seedRun1 adds task id with allowed and an ended first run that reported res, so the scheduler starts run 2.
func (r *mergeRig) seedRun1(id model.TaskID, allowed []string, res model.Result) {
	r.t.Helper()
	task := ownerTask(id)
	task.AllowedPaths = allowed
	r.addTask(task)
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		run := model.Run{ID: RunID(id, 1), TaskID: id, Number: 1, Slot: 1, Worker: model.Worker{Agent: AgentName(id, 1)}}
		if err := tx.CreateRun(ctx, run); err != nil {
			return err
		}
		if err := tx.SetLateResult(ctx, run.ID, res); err != nil {
			return err
		}
		return tx.SetRunState(ctx, run.ID, model.RunFailed, "seeded")
	})
}

// blockedRun2 seeds run 1 with res, starts the scheduler and reports run 2 blocked.
func (r *mergeRig) blockedRun2(res model.Result) model.Run {
	r.t.Helper()
	r.seedRun1("a1", widenBase, res)
	r.start()
	r.until(r.runIn(RunID("a1", 2), model.RunWorking))
	run := r.run(RunID("a1", 2))
	r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "need docs"})
	return run
}

// see SCENARIOS SC-7
func TestScopeRepost(t *testing.T) {
	parallel(t)
	t.Run("SC-7_a_widening_after_a_blocked_run_posts_on_the_PR_an_earlier_run_reported", func(t *testing.T) {
		r, sc := widenRig(t, mergeConfig(), nil)
		svc := r.withOwner()
		r.blockedRun2(donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if err := svc.WidenScope(t.Context(), "a1", []string{docsGlob}, "follow-on docs"); err != nil {
			t.Fatal(err)
		}
		r.drained()
		want := []scopeCall{{PR: prNumber, Head: greenPR().HeadSHA, Allowed: []string{scopeDir, docsGlob}}}
		if d := cmp.Diff(want, sc.posted()); d != "" {
			t.Errorf("scope posts (-want +got):\n%s", d)
		}
	})

	t.Run("SC-7_a_task_without_a_PR_gets_no_post", func(t *testing.T) {
		r, sc := widenRig(t, mergeConfig(), nil)
		svc := r.withOwner()
		r.blockedRun2(model.Result{Kind: model.ResultNothing, Text: "nothing yet"})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if err := svc.WidenScope(t.Context(), "a1", []string{docsGlob}, "follow-on docs"); err != nil {
			t.Fatal(err)
		}
		r.drained()
		if got := r.events("a1", model.EventScopeWidened); len(got) != 1 {
			t.Fatalf("scope_widened %q, want one", got)
		}
		if got := sc.posted(); len(got) != 0 {
			t.Errorf("scope posts %+v, want none", got)
		}
	})
}

// see SCENARIOS SC-8
func TestScopeWorkerEntry(t *testing.T) {
	parallel(t)
	t.Run("SC-8_a_blocked_report_with_scope_red_on_plain_files_is_widened_without_a_stuck_question", func(t *testing.T) {
		r, sc := widenRig(t, widenConfig(), plainFiles)
		r.withOwner()
		r.blockedRun2(donePR)
		r.until(func() bool { return len(r.events("a1", model.EventScopeWidened)) == 1 })
		r.drained()
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task state = %s, want no owner question", got)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := sc.posted(); len(got) == 0 || got[len(got)-1].PR != prNumber {
			t.Errorf("scope posts %+v, want one on #%d", got, prNumber)
		}
	})

	t.Run("SC-8_a_worker_scope_question_on_plain_files_is_answered_by_fanind", func(t *testing.T) {
		r, _ := widenRig(t, widenConfig(), nil)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		if _, err := svc.AskRun(t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", RunID: run.ID, Project: projAlpha,
			Kind: model.QuestionScope, Question: "alpha: may I touch the docs?", WidenPaths: plainFiles,
			Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}}); err != nil {
			t.Fatal(err)
		}
		r.until(func() bool { return len(r.events("a1", model.EventScopeWidened)) == 1 })
		r.drained()
		qs, err := r.st.TaskQuestions(t.Context(), "a1")
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].Answer != model.ScopeWiden || qs[0].AnsweredBy != model.AnsweredByFanin {
			t.Errorf("questions %+v, want one answered %q by %s", qs, model.ScopeWiden, model.AnsweredByFanin)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})
}

// pushRefused starts task a1 and reports its run blocked on files the push guard refused, before any PR.
func (r *mergeRig) pushRefused(files []string) model.Run {
	r.t.Helper()
	r.start()
	run := r.startScoped("a1", widenBase)
	r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
		Text: pushRefusedText, WidenPaths: files})
	return run
}

// see SCENARIOS SC-9
func TestScopePushRefused(t *testing.T) {
	parallel(t)
	t.Run("SC-9_a_push_refused_on_a_plain_file_is_widened_and_the_worker_nudged", func(t *testing.T) {
		r, sc := widenRig(t, widenConfig(), nil)
		r.withOwner()
		run := r.pushRefused(plainFiles)
		if got := r.nudgedWith(run, 1); !strings.Contains(got, readmeFile) {
			t.Errorf("nudge = %q, want it to name %s", got, readmeFile)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		r.drained()
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		widened := r.fullEvents("a1", model.EventScopeWidened)
		if len(widened) != 1 || widened[0].Actor != model.ActorFanind {
			t.Errorf("scope_widened = %+v, want one by %s", widened, model.ActorFanind)
		}
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 1 || ds[0].TaskID != "a1" || ds[0].DecidedBy != model.ActorFanind {
			t.Errorf("decisions = %+v, want one on a1 taken by %s", ds, model.ActorFanind)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
		if got := sc.posted(); len(got) != 0 {
			t.Errorf("scope posts %+v, want none without a PR", got)
		}
	})

	t.Run("SC-9_files_already_in_scope_are_not_weighed_again", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		r.withOwner()
		r.pushRefused(append([]string{scopeDir + "widen.go"}, plainFiles...))
		r.checkRefused("a1", plainFiles, scope.RefusedGuard)
	})

	t.Run("SC-9_the_owner's_widen_nudges_the_worker_to_push_again", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		svc := r.withOwner()
		run := r.pushRefused(plainFiles)
		answer(t, svc, "a1", r.checkRefused("a1", plainFiles, scope.RefusedGuard), "1")
		if got := r.nudgedWith(run, 1); !strings.Contains(got, readmeFile) {
			t.Errorf("nudge = %q, want it to name %s", got, readmeFile)
		}
		r.until(r.taskIn("a1", model.TaskRunning))
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})

	t.Run("SC-9_the_owner's_leave_as_is_goes_to_the_stuck_question", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		svc := r.withOwner()
		run := r.pushRefused(plainFiles)
		answer(t, svc, "a1", r.checkRefused("a1", plainFiles, scope.RefusedGuard), "2")
		r.until(func() bool { return len(r.events("a1", model.EventQuestionAsked)) == 2 })
		r.drained()
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges %q, want none", got)
		}
		if d := cmp.Diff(widenBase, r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})

	t.Run("SC-9_without_the_owner_service_a_refusal_still_reaches_the_owner", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		r.pushRefused(plainFiles)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.drained()
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
	})

	cases := []struct {
		name string
		cfg  config.Config
		rule scope.Refusal
	}{
		{name: "SC-9_a_push_refused_on_a_guard_path_asks_the_owner", cfg: guardConfig(), rule: scope.RefusedGuard},
		{name: "SC-9_a_push_refused_with_scope_auto_widen_off_asks_the_owner", cfg: mergeConfig(),
			rule: scope.RefusedOff},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := widenRig(t, tc.cfg, nil)
			r.withOwner()
			run := r.pushRefused(plainFiles)
			r.checkRefused("a1", plainFiles, tc.rule)
			if got := r.task("a1").State; got != model.TaskNeedsOwner {
				t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
			}
			if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
				t.Errorf("nudges %q, want none", got)
			}
		})
	}
}

// see SCENARIOS SC-9
func TestScopeWidenFailsClosed(t *testing.T) {
	clk := clock.NewManual(epoch)
	s := loopSched(t, closedStore(t, clk), clk)
	p := s.d.Config.Projects[0]
	run := model.Run{ID: RunID("a1", 1), TaskID: "a1"}
	task := model.Task{ID: "a1", AllowedPaths: widenBase}
	res := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x", WidenPaths: plainFiles}
	ev := model.Event{TaskID: "a1", RunID: run.ID}
	steps := []struct {
		name string
		call func() error
	}{
		{"SC-9_a_blocked_report_with_widen_paths", func() error { return s.blocked(t.Context(), p, task, run, res) }},
		{"SC-8_a_scope_question", func() error { return s.scopeAsked(t.Context(), p, ev) }},
		{"SC-6_an_answered_scope_question", func() error { return s.scopeAnswered(t.Context(), p, ev) }},
		{"SC-8_a_nudge_on", func() error { return s.nudgeOn(t.Context(), p, run, prompt.NudgeScopeWidened, readmeFile) }},
		{"SC-17_the_open_scope_question_of_a_run", func() error { _, err := s.scopeQuestionOpen(t.Context(), run); return err }},
		{"SC-7_the_held_PR", func() error { _, err := s.heldPR(t.Context(), task); return err }},
		{"SC-7_the_latest_run", func() error { _, err := s.latestRun(t.Context(), "a1"); return err }},
	}
	for _, st := range steps {
		t.Run(st.name+"_on_an_unreadable_store_is_an_error", func(t *testing.T) {
			if err := st.call(); err == nil {
				t.Error("err = nil, want the store's error")
			}
		})
	}
}

// distinctDirs returns n files each in a directory of its own, so none can be compacted.
func distinctDirs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "pkg" + strconv.Itoa(i) + "/f.go"
	}
	return out
}

// see SCENARIOS SC-10
func TestScopeWidenCap(t *testing.T) {
	parallel(t)
	pkgFiles := []string{"cmd/a.go", "cmd/b.go", "cmd/c.go"}

	t.Run("SC-10_fanind_widens_over_the_entry_cap_with_a_compacted_list", func(t *testing.T) {
		r, _ := widenRig(t, widenConfig(), pkgFiles)
		r.start()
		run := r.startScoped("a1", distinctDirs(19))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.drained()
		if d := cmp.Diff(append(distinctDirs(19), "cmd/*.go"), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
	})

	t.Run("SC-10_the_widen_option_of_a_scope_question_over_the_cap_succeeds_when_it_compacts", func(t *testing.T) {
		cfg := widenConfig()
		cfg.Projects[0].ScopeAutoWiden = false
		r, _ := widenRig(t, cfg, pkgFiles)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", distinctDirs(19))
		r.report(run, donePR)
		q := r.checkRefusedFrom("a1", distinctDirs(19), pkgFiles, scope.RefusedOff)
		answer(t, svc, "a1", q, "1")
		r.until(r.taskIn("a1", model.TaskDone))
		if d := cmp.Diff(append(distinctDirs(19), "cmd/*.go"), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})

	t.Run("SC-11_a_widen_that_cannot_compact_under_the_cap_offers_no_widen_option", func(t *testing.T) {
		cfg := widenConfig()
		cfg.Projects[0].ScopeAutoWiden = false
		r, _ := widenRig(t, cfg, plainFiles)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", distinctDirs(scope.MaxPaths))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.drained()
		qs, err := r.st.OpenQuestions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) != 1 || qs[0].TaskID != "a1" || qs[0].Kind == model.QuestionScope || len(qs[0].WidenPaths) != 0 {
			t.Fatalf("open questions %+v, want one non-scope question without widen paths", qs)
		}
		for _, o := range qs[0].Options {
			if o.Label == model.ScopeWiden {
				t.Errorf("option %q offered, want no widen option", o.Label)
			}
		}
		if !strings.Contains(qs[0].Question, string(scope.RefusedEntryCap)) {
			t.Errorf("question %q, want it to state the overflow %q", qs[0].Question, scope.RefusedEntryCap)
		}
		if d := cmp.Diff(distinctDirs(scope.MaxPaths), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})
}

// workerScopeQuestion starts task a1 and has its run ask a scope question on files, as fanin_ask does.
func (r *mergeRig) workerScopeQuestion(svc interface {
	AskRun(context.Context, model.OwnerQuestion) (string, error)
}, files []string) model.Run {
	r.t.Helper()
	r.start()
	run := r.startScoped("a1", widenBase)
	if _, err := svc.AskRun(r.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", RunID: run.ID, Project: projAlpha,
		Kind: model.QuestionScope, Question: "alpha: may I touch the docs?", WidenPaths: files,
		Options: []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}}); err != nil {
		r.t.Fatal(err)
	}
	return run
}

// see SCENARIOS SC-17
func TestScopeBlockedBeforeWidening(t *testing.T) {
	parallel(t)
	t.Run("SC-17_a_blocked_report_while_the_scope_question_is_open_resumes_once_it_is_widened", func(t *testing.T) {
		r, _ := widenRig(t, mergeConfig(), nil)
		svc := r.withOwner()
		run := r.workerScopeQuestion(svc, plainFiles)
		q := r.scopeQuestion("a1")
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: "files outside allowed_paths", WidenPaths: plainFiles})
		r.drained()
		answer(t, svc, "a1", q, "1")
		if got := r.nudgedWith(run, 1); !strings.Contains(got, readmeFile) {
			t.Errorf("nudge = %q, want it to name %s", got, readmeFile)
		}
		r.until(r.taskIn("a1", model.TaskRunning))
		r.drained()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
		if d := cmp.Diff(append(slices.Clone(widenBase), plainFiles...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		open, err := r.st.OpenTaskQuestion(t.Context(), "a1")
		if err == nil {
			t.Errorf("open question %+v, want none", open)
		}
	})

	t.Run("SC-17_a_blocked_report_without_paths_is_held_too", func(t *testing.T) {
		r, _ := widenRig(t, mergeConfig(), nil)
		svc := r.withOwner()
		run := r.workerScopeQuestion(svc, plainFiles)
		q := r.scopeQuestion("a1")
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: "files outside allowed_paths"})
		r.drained()
		answer(t, svc, "a1", q, "1")
		r.until(r.taskIn("a1", model.TaskRunning))
		r.drained()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run state = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("SC-17_a_blocked_report_whose_paths_the_scope_covers_nudges_without_a_stuck_question", func(t *testing.T) {
		r, _ := widenRig(t, mergeConfig(), nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", append(slices.Clone(widenBase), plainFiles...))
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: plainFiles})
		if got := r.nudgedWith(run, 1); !strings.Contains(got, readmeFile) {
			t.Errorf("nudge = %q, want it to name %s", got, readmeFile)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		r.drained()
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task state = %s, want %s", got, model.TaskRunning)
		}
	})
}

// TestScopeImpliedSC24 covers SCENARIOS SC-24: the files the task's scope implies are recorded on the run as one
// decision by fanind, and the gate goes on without a scope question.
func TestScopeImpliedSC24(t *testing.T) {
	parallel(t)
	t.Run("SC-24_implied_files_are_recorded_and_the_task_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.scopes = &fakeScopes{state: forge.StatusSuccess, implied: []scope.Implied{
			{Path: "internal/scope/a_test.go", Rule: scope.RuleTestSibling}}}
		r.start()
		run := r.startScoped("a1", []string{"internal/scope/a.go"})
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatalf("Decisions = %v", err)
		}
		if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind || ds[0].RunID != run.ID ||
			!strings.Contains(ds[0].Question, "internal/scope/a_test.go") ||
			!strings.Contains(ds[0].Why, string(scope.RuleTestSibling)) {
			t.Fatalf("decisions = %+v, want one by fanind on %s naming a_test.go and its rule", ds, run.ID)
		}
	})
	t.Run("SC-24_no_implied_file_records_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.scopes = &fakeScopes{state: forge.StatusSuccess}
		r.start()
		run := r.startScoped("a1", []string{"internal/scope/a.go"})
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if ds, err := r.st.Decisions(t.Context(), false); err != nil || len(ds) != 0 {
			t.Fatalf("decisions = %+v, %v, want none", ds, err)
		}
	})
}

// askScope has the worker of run ask a scope question with paths whose option rec is recommended.
func (r *mergeRig) askRecScope(svc *owner.Service, run model.Run, paths []string, rec int) {
	r.t.Helper()
	if _, err := svc.AskRun(r.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", RunID: run.ID, Project: projAlpha,
		Kind: model.QuestionScope, Question: "alpha: the docs need a change too", WidenPaths: paths,
		Recommended: rec,
		Options:     []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}}); err != nil {
		r.t.Fatal(err)
	}
}

// openScopeQuestion reads the one scope question of a1 still open once the loop is settled.
func (r *mergeRig) openScopeQuestion() model.OwnerQuestion {
	r.t.Helper()
	r.drained()
	q, err := r.st.OpenTaskQuestion(r.t.Context(), "a1")
	if err != nil {
		r.t.Fatalf("open question of a1: %v", err)
	}
	return q
}

// see SCENARIOS SC-30
func TestScopeQuestionRecommended(t *testing.T) {
	parallel(t)
	t.Run("SC-30_a_keep_scope_recommendation_is_never_answered_by_fanind", func(t *testing.T) {
		r, _ := widenRig(t, widenConfig(), nil)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.askRecScope(svc, run, plainFiles, 1)
		q := r.openScopeQuestion()
		if q.Answer != "" || q.Question != "alpha: the docs need a change too" {
			t.Errorf("question %+v, want it open and untouched", q)
		}
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
		if d := cmp.Diff(widenBase, r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
	})

	t.Run("SC-30_one_protected_path_among_many_keeps_the_question_and_names_it", func(t *testing.T) {
		r, _ := widenRig(t, widenConfig(), nil)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		paths := []string{"docs/a.md", "docs/b.md", "Makefile", "docs/c.md"}
		r.askRecScope(svc, run, paths, 0)
		q := r.openScopeQuestion()
		if !strings.Contains(q.Question, "Makefile") || strings.Contains(q.Question, "docs/a.md,") {
			t.Errorf("question = %q, want the protected path Makefile named", q.Question)
		}
		if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
			t.Errorf("scope_widened %q, want none", got)
		}
		if ds, err := r.st.Decisions(t.Context(), false); err != nil || len(ds) != 0 {
			t.Errorf("decisions = %+v, %v; want none", ds, err)
		}
	})

	t.Run("SC-30_a_workflow_directory_keeps_the_question", func(t *testing.T) {
		r, _ := widenRig(t, widenConfig(), nil)
		svc := r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.askRecScope(svc, run, []string{".github/"}, 0)
		if q := r.openScopeQuestion(); !strings.Contains(q.Question, ".github/") {
			t.Errorf("question = %q, want .github/ named", q.Question)
		}
	})

	t.Run("SC-30_task_owned_directories_are_widened_without_an_owner_question_and_the_decision_is_recorded",
		func(t *testing.T) {
			r, _ := widenRig(t, widenConfig(), nil)
			svc := r.withOwner()
			r.start()
			run := r.startScoped("a1", widenBase)
			paths := []string{"docs/dev/", "internal/owner/*.go"}
			r.askRecScope(svc, run, paths, 0)
			r.until(func() bool { return len(r.events("a1", model.EventScopeWidened)) == 1 })
			r.drained()
			qs, err := r.st.TaskQuestions(t.Context(), "a1")
			if err != nil {
				t.Fatal(err)
			}
			if len(qs) != 1 || qs[0].Answer != model.ScopeWiden || qs[0].AnsweredBy != model.AnsweredByFanin {
				t.Errorf("questions %+v, want one answered %q by %s", qs, model.ScopeWiden, model.AnsweredByFanin)
			}
			if d := cmp.Diff(append(slices.Clone(widenBase), paths...), r.task("a1").AllowedPaths); d != "" {
				t.Errorf("allowed_paths (-want +got):\n%s", d)
			}
			ds, err := r.st.Decisions(t.Context(), false)
			if err != nil {
				t.Fatal(err)
			}
			if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind || ds[0].RunID != run.ID ||
				!strings.Contains(ds[0].Question, "docs/dev/") || !strings.Contains(ds[0].Why, "the docs need a change too") {
				t.Errorf("decisions = %+v, want one by %s with the paths and the worker's reason", ds, model.ActorFanind)
			}
			widened := r.fullEvents("a1", model.EventScopeWidened)
			if len(widened) != 1 || widened[0].Actor != model.ActorFanind ||
				!strings.Contains(widened[0].Detail, "the docs need a change too") {
				t.Errorf("scope_widened = %+v, want one by %s with the worker's reason", widened, model.ActorFanind)
			}
		})
}

// see SCENARIOS SC-30
func TestScopeRaisedMarkerSC30(t *testing.T) {
	for name, text := range map[string]string{"ask": ScopeAskText, "overflow": ScopeOverflowText} {
		t.Run("SC-30_marker_in_"+name, func(t *testing.T) {
			if !strings.Contains(text, scopeRaisedMarker) {
				t.Errorf("%q lacks the marker %q fanind uses to skip its own questions", text, scopeRaisedMarker)
			}
		})
	}
}

// see SCENARIOS SC-32
func TestScopeDocsWiden(t *testing.T) {
	parallel(t)
	docs := []string{"docs/dev/spec/sweep.md", "docs/dev/scenarios/SW-sweep.md"}
	run := func(t *testing.T, files []string) (*mergeRig, model.Run) {
		t.Helper()
		cfg := widenConfig()
		cfg.Projects[0].ScopeAutoWiden = false
		r, _ := widenRig(t, cfg, nil)
		r.withOwner()
		r.start()
		task := ownerTask("a1")
		task.AllowedPaths, task.FixLane = widenBase, true
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		run := r.run(RunID("a1", 1))
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: pushRefusedText, WidenPaths: files})
		return r, run
	}
	t.Run("SC-32_a_doc_only_refusal_on_a_fix_lane_task_is_widened_without_a_question", func(t *testing.T) {
		r, run := run(t, docs)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.drained()
		if d := cmp.Diff(append(slices.Clone(widenBase), docs...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
		if got := r.fullEvents("a1", model.EventScopeWidened); len(got) != 1 || got[0].Actor != model.ActorFanind {
			t.Errorf("scope_widened = %+v, want one by %s", got, model.ActorFanind)
		}
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind {
			t.Errorf("decisions = %+v, want one taken by %s", ds, model.ActorFanind)
		}
	})
	t.Run("SC-32_a_refusal_with_a_workflow_file_still_asks", func(t *testing.T) {
		files := append(slices.Clone(docs), ".github/workflows/ci.yml")
		r, _ := run(t, files)
		r.checkRefused("a1", files, scope.RefusedOff)
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("SC-32_a_refusal_with_a_guard_file_still_asks", func(t *testing.T) {
		files := append(slices.Clone(docs), ".golangci.yml")
		r, _ := run(t, files)
		r.checkRefused("a1", files, scope.RefusedOff)
	})
}

// see SCENARIOS SC-33
func TestScopeFeatureMapSC33(t *testing.T) {
	parallel(t)
	maps := []string{".claude/skills/verify-honeycomb/features/cull-grid.md",
		".claude/skills/verify-honeycomb/features/library-setup.md"}
	hook := []string{".claude/hooks/pre-push.sh"}
	settings := []string{".claude/settings.json"}
	widened := func(t *testing.T, r *mergeRig, files []string) {
		t.Helper()
		r.until(func() bool { return len(r.events("a1", model.EventScopeWidened)) == 1 })
		r.drained()
		if d := cmp.Diff(append(slices.Clone(widenBase), files...), r.task("a1").AllowedPaths); d != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", d)
		}
		if got := r.fullEvents("a1", model.EventScopeWidened); len(got) != 1 || got[0].Actor != model.ActorFanind {
			t.Errorf("scope_widened = %+v, want one by %s", got, model.ActorFanind)
		}
	}
	for name, files := range map[string][]string{"feature_map": maps} {
		t.Run("SC-33_"+name+"_is_widened_by_fanind_on_a_refused_push", func(t *testing.T) {
			r, _ := widenRig(t, widenConfig(), nil)
			r.withOwner()
			r.pushRefused(files)
			widened(t, r, files)
		})
		t.Run("SC-33_"+name+"_is_widened_by_fanind_on_a_scope_question", func(t *testing.T) {
			r, _ := widenRig(t, widenConfig(), nil)
			svc := r.withOwner()
			r.start()
			run := r.startScoped("a1", widenBase)
			r.askRecScope(svc, run, files, 0)
			widened(t, r, files)
		})
	}
	for name, files := range map[string][]string{"hook": hook, "settings": settings,
		"map_with_settings": append(slices.Clone(maps), settings...)} {
		t.Run("SC-33_"+name+"_still_asks_on_a_refused_push", func(t *testing.T) {
			r, _ := widenRig(t, widenConfig(), nil)
			r.withOwner()
			r.pushRefused(files)
			r.checkRefused("a1", files, scope.RefusedProtected)
			if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
				t.Errorf("scope_widened %q, want none", got)
			}
		})
		t.Run("SC-33_"+name+"_still_asks_on_a_scope_question", func(t *testing.T) {
			r, _ := widenRig(t, widenConfig(), nil)
			svc := r.withOwner()
			r.start()
			run := r.startScoped("a1", widenBase)
			r.askRecScope(svc, run, files, 0)
			if q := r.openScopeQuestion(); !strings.Contains(q.Question, files[len(files)-1]) {
				t.Errorf("question = %q, want %s named", q.Question, files[len(files)-1])
			}
			if got := r.events("a1", model.EventScopeWidened); len(got) != 0 {
				t.Errorf("scope_widened %q, want none", got)
			}
		})
	}
}
