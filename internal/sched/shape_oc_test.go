package sched

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
)

const (
	ocBranch = "oc/fix-alpha"
	ocRepo   = "owner/alpha"
	promptA1 = "do a1"
)

var committed = model.Result{Kind: model.ResultCommitted, Branch: ocBranch}

// fakeOC delivers and reviews opencode branches; log holds "deliver <branch>" and "review #<n>" in order.
type fakeOC struct {
	mu        sync.Mutex
	log       []string
	pushErr   error
	reviewErr error
	// reviewed is the task of each review.
	reviewed []model.TaskID
}

func (f *fakeOC) Deliver(_ context.Context, _ config.Project, branch string) (OCPR, error) {
	offLoop("OC.Deliver")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, "deliver "+branch)
	return OCPR{Repo: ocRepo, Number: prNumber}, f.pushErr
}

func (f *fakeOC) Review(_ context.Context, _ config.Project, pr OCPR) error {
	offLoop("OC.Review")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, "review "+pr.Repo+"#"+strconv.Itoa(pr.Number))
	f.reviewed = append(f.reviewed, pr.TaskID)
	return f.reviewErr
}

func (f *fakeOC) reviews() []model.TaskID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reviewed)
}

func (f *fakeOC) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

// committedTwice reports committed, waits for the nudge and the working run, and reports it again.
func committedTwice(r *mergeRig, run model.Run) {
	r.t.Helper()
	r.report(run, committed)
	r.nudgedWith(run, 1)
	r.until(r.runIn(run.ID, model.RunWorking))
	r.report(run, committed)
}

// ocRig is a PR rig with opencode delivery and the sandbox review whose forge shows the oc branch as the PR head.
func ocRig(t *testing.T, oc *fakeOC) *mergeRig {
	t.Helper()
	pr := greenPR()
	pr.HeadBranch = ocBranch
	cfg := mergeConfig()
	cfg.Projects[0].ReviewKind = config.ReviewKindOpencode
	r := prRig(t, cfg, pr)
	r.ocPush, r.ocReview = oc, oc
	return r
}

// claudeOCRig is a PR rig with opencode delivery and review_kind claude: the forge shows the oc branch without a
// review, the Claude reviewer posts green at it.
func claudeOCRig(t *testing.T, oc *fakeOC, merge string) (*mergeRig, *fakeReviewer) {
	t.Helper()
	first, posted := noReviewPR(headFirst), greenAt(headFirst)
	first.HeadBranch, posted.HeadBranch = ocBranch, ocBranch
	cfg := mergeConfig()
	cfg.Projects[0].ReviewKind, cfg.Projects[0].OCMerge = config.ReviewKindClaude, merge
	r, rv := reviewRig(t, cfg, first, posted)
	r.ocPush, r.ocReview = oc, oc
	return r, rv
}

func TestCommitted(t *testing.T) {
	parallel(t)
	t.Run("OC-1_a_committed_opencode_branch_is_pushed_reviewed_and_gated_as_its_PR", func(t *testing.T) {
		oc := &fakeOC{}
		r := ocRig(t, oc)
		r.start()
		run := r.startPR("a1", kindOC)
		r.report(run, committed)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{"deliver " + ocBranch, "review " + ocRepo + "#42"}, oc.calls()); diff != "" {
			t.Errorf("oc calls (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]model.TaskID{"a1"}, oc.reviews()); diff != "" {
			t.Errorf("tasks of the reviews, which read their scope by it (SC-62) (-want +got):\n%s", diff)
		}
		got := r.run(run.ID)
		if got.Result == nil || got.Result.Kind != model.ResultDonePR || got.Result.PR != prNumber {
			t.Errorf("run result = %+v, want done_pr #42", got.Result)
		}
		if got.Branch != ocBranch {
			t.Errorf("run branch = %q, want %q", got.Branch, ocBranch)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-2_COMMITTED_from_a_Claude_worker_is_an_ERROR", func(t *testing.T) {
		oc := &fakeOC{}
		r := ocRig(t, oc)
		r.start()
		run := r.startPR("a1", "")
		committedTwice(r, run)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail) || !strings.Contains(got, kindCC) {
			t.Errorf("task detail = %q, want an ERROR naming the %s worker", got, kindCC)
		}
		r.noMerge()
		if got := oc.calls(); len(got) != 0 {
			t.Errorf("oc calls = %q, want none", got)
		}
	})

	t.Run("OC-22_an_interim_committed_from_a_Claude_worker_is_nudged_and_the_run_stays_open", func(t *testing.T) {
		oc := &fakeOC{}
		r := ocRig(t, oc)
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, committed)
		want, err := prompt.Render(prompt.NudgePushed, prompt.Vars{Repo: pathAlpha, Base: baseMain, Hint: ocBranch})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.nudgedWith(run, 1); got != want {
			t.Errorf("nudge = %q, want %q", got, want)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		if got := r.task("a1").State; got != model.TaskRunning {
			t.Errorf("task = %s, want %s", got, model.TaskRunning)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions = %d, want none: the owner was never asked", n)
		}
		if got := oc.calls(); len(got) != 0 {
			t.Errorf("oc calls = %q, want none", got)
		}
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("OC-19_a_done_pr_after_the_ERROR_is_gated_instead_of_dropped", func(t *testing.T) {
		oc := &fakeOC{}
		r := ocRig(t, oc)
		r.start()
		run := r.startPR("a1", "")
		committedTwice(r, run)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := oc.calls(); len(got) != 0 {
			t.Errorf("oc calls = %q, want none", got)
		}
	})

	t.Run("OC-19_OA-51_a_done_pr_after_another_owner_question_is_gated", func(t *testing.T) {
		r := ocRig(t, &fakeOC{})
		r.start()
		run := r.startPR("a1", "")
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: whichWay})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("OC-19_a_result_older_than_the_move_to_the_owner_is_not_taken_again", func(t *testing.T) {
		r := ocRig(t, &fakeOC{})
		r.start()
		run := r.startPR("a1", "")
		r.report(run, model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: whichWay})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.onLoop(func(ctx context.Context) {
			if err := r.s.onStoreEvent(ctx, model.Event{Type: model.EventResultReported, Project: projAlpha,
				TaskID: "a1", RunID: run.ID}); err != nil {
				t.Errorf("replay the result: %v", err)
			}
		})
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task state = %s, want needs_owner", got)
		}
	})

	stops := []struct {
		name      string
		oc        *fakeOC
		calls     []string
		wantInErr string
	}{
		{"OC-6_a_refused_push_stops_with_ERROR_before_the_review_and_the_gate",
			&fakeOC{pushErr: errors.New("push of oc/fix-alpha refused (it is never forced)")},
			[]string{"deliver " + ocBranch}, "it is never forced"},
		{"OC-6_a_failed_review_stops_with_ERROR_before_the_gate",
			&fakeOC{reviewErr: errors.New("the review changed the clone, not posted")},
			[]string{"deliver " + ocBranch, "review " + ocRepo + "#42"}, "not posted"},
	}
	for _, tc := range stops {
		t.Run(tc.name, func(t *testing.T) {
			r := ocRig(t, tc.oc)
			r.start()
			run := r.startPR("a1", kindOC)
			r.report(run, committed)
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail) || !strings.Contains(got, tc.wantInErr) {
				t.Errorf("task detail = %q, want an ERROR with %q", got, tc.wantInErr)
			}
			if diff := cmp.Diff(tc.calls, tc.oc.calls()); diff != "" {
				t.Errorf("oc calls (-want +got):\n%s", diff)
			}
			if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
				t.Errorf("verdicts = %q, want none", v)
			}
			r.noMerge()
		})
	}

	t.Run("OC-6_no_opencode_delivery_configured_is_an_ERROR", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", kindOC)
		r.report(run, committed)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail) {
			t.Errorf("task detail = %q, want an ERROR", got)
		}
		r.noMerge()
	})
}

// see SCENARIOS OC-11
func TestCommittedClaudeReview(t *testing.T) {
	parallel(t)
	t.Run("OC-11_review_kind_claude_delivers_and_the_Claude_review_gates_the_opencode_PR", func(t *testing.T) {
		oc := &fakeOC{}
		r, rv := claudeOCRig(t, oc, config.OCMergeAuto)
		r.start()
		run := r.startPR("a1", kindOC)
		r.report(run, committed)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{"deliver " + ocBranch}, oc.calls()); diff != "" {
			t.Errorf("oc calls (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("Claude reviewed heads (-want +got):\n%s", diff)
		}
		v := r.events("a1", model.EventGateVerdict)
		if len(v) == 0 || !strings.HasSuffix(v[len(v)-1], "("+OCAutoNote+")") {
			t.Errorf("verdicts = %q, want an opencode auto green last", v)
		}
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-11_oc_merge_manual_waits_for_the_go_after_the_Claude_review", func(t *testing.T) {
		r, rv := claudeOCRig(t, &fakeOC{}, config.OCMergeManual)
		r.start()
		run := r.startPR("a1", kindOC)
		r.report(run, committed)
		r.until(func() bool {
			v := r.events("a1", model.EventGateVerdict)
			return len(v) > 0 && strings.HasSuffix(v[len(v)-1], OCManualNote)
		})
		if diff := cmp.Diff([]string{headFirst}, rv.reviewed()); diff != "" {
			t.Errorf("Claude reviewed heads (-want +got):\n%s", diff)
		}
		r.noMerge()
	})

	t.Run("OC-11_review_kind_claude_without_the_Claude_reviewer_is_an_ERROR_before_the_push", func(t *testing.T) {
		oc := &fakeOC{}
		r, _ := claudeOCRig(t, oc, config.OCMergeAuto)
		r.reviewer = nil
		r.start()
		run := r.startPR("a1", kindOC)
		r.report(run, committed)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, GateErrorDetail) || !strings.Contains(got, ocBranch) {
			t.Errorf("task detail = %q, want an ERROR naming %s", got, ocBranch)
		}
		if got := oc.calls(); len(got) != 0 {
			t.Errorf("oc calls = %q, want none", got)
		}
	})

	t.Run("OC-11_review_kind_opencode_without_the_sandbox_review_is_refused_at_New", func(t *testing.T) {
		r := ocRig(t, &fakeOC{})
		d := withRequired(t, Deps{Config: r.cfg, OCDeliver: &fakeOC{}})
		if _, err := New(d); !errors.Is(err, ErrMissingDep) || !strings.Contains(err.Error(), "Deps.OCReview") {
			t.Errorf("New = %v, want ErrMissingDep naming Deps.OCReview (FP-22)", err)
		}
	})
}

func TestOpencodeSpec(t *testing.T) {
	parallel(t)
	t.Run("SP-9_an_opencode_spec_names_its_kind_and_base", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		h.addTask(model.Task{ID: "a1", Title: "oc", Prompt: promptA1, OwnerTask: true, WorkerKind: kindOC})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		specs := h.rt.starts()
		if len(specs) != 1 || specs[0].Kind != runtime.KindOpencode || specs[0].Base != baseMain {
			t.Errorf("specs = %+v, want one opencode spec on %s", specs, baseMain)
		}
	})

	refused := []struct {
		name string
		edit func(*config.Config, *model.Task)
	}{
		{"SP-9_an_opencode_task_on_a_Gitea_project_is_refused", func(c *config.Config, _ *model.Task) {
			c.Projects[0].Forge = "gt"
		}},
		{"SP-9_an_opencode_analysis_is_refused", func(_ *config.Config, task *model.Task) {
			task.Shape = model.ShapeAnalysis
		}},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			task := model.Task{ID: "a1", Title: "oc", Prompt: promptA1, OwnerTask: true, WorkerKind: kindOC}
			tc.edit(&cfg, &task)
			h := newHarness(t, cfg)
			h.start()
			h.addTask(task)
			h.until(h.taskIn("a1", model.TaskFailed))
			got := h.events("a1", model.EventTaskState)
			if !strings.Contains(got[len(got)-1], ErrWorkerKind.Error()) {
				t.Errorf("detail = %q, want %v", got[len(got)-1], ErrWorkerKind)
			}
			if specs := h.rt.starts(); len(specs) != 0 {
				t.Errorf("specs = %+v, want none", specs)
			}
		})
	}
}
