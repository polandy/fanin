package sched

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

const mockupPath = "docs/dev/mockups/board.html"

var mockupPR = model.Result{Kind: model.ResultDonePR, PR: prNumber, Text: "board mockup at " + mockupPath}

// mockupAsked starts a1, reports a green mockup PR and waits for the open mockup question.
func (r *mockupRig) mockupAsked() (model.Run, model.OwnerQuestion) {
	r.t.Helper()
	run := r.startPR("a1", "")
	r.report(run, mockupPR)
	r.until(r.taskIn("a1", model.TaskNeedsOwner))
	qs := r.openQuestions()
	if len(qs) != 1 || qs[0].Kind != model.QuestionMockup {
		r.t.Fatalf("open questions = %+v, want one %s question", qs, model.QuestionMockup)
	}
	return run, qs[0]
}

type mockupRig struct {
	*mergeRig
	svc *owner.Service
}

func newMockupRig(t *testing.T) *mockupRig {
	t.Helper()
	r := &mockupRig{mergeRig: prRig(t, mergeConfig())}
	r.svc = r.withOwner()
	r.start()
	return r
}

func TestMockupApproval(t *testing.T) {
	parallel(t)
	t.Run("MG-13_a_green_mockup_run_waits_for_the_owner", func(t *testing.T) {
		r := newMockupRig(t)
		_, q := r.mockupAsked()
		if want := "approve mockup " + mockupPath + "?"; !strings.Contains(q.Question, want) {
			t.Errorf("question = %q, want it to contain %q", q.Question, want)
		}
		var labels []string
		for _, o := range q.Options {
			labels = append(labels, o.Label)
		}
		if diff := cmp.Diff([]string{owner.MockupApprove, owner.MockupChanges, owner.MockupReject}, labels); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		r.noMerge()
	})
	t.Run("MG-13_a_task_marked_design_waits_without_a_path", func(t *testing.T) {
		r := newMockupRig(t)
		task := ownerTask("a1")
		task.Labels = []string{MockupLabel}
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.report(r.run(RunID("a1", 1)), donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if qs := r.openQuestions(); len(qs) != 1 || qs[0].Kind != model.QuestionMockup ||
			!strings.Contains(qs[0].Question, "approve mockup #42?") {
			t.Errorf("open questions = %+v, want one mockup question about #42", qs)
		}
		r.noMerge()
	})
	t.Run("AF-5_a_mockup_question_links_the_files_the_run_reported", func(t *testing.T) {
		r := newMockupRig(t)
		run := r.startPR("a1", "")
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prNumber, Attachments: []model.Attachment{
			{Name: "board.html", Data: []byte("<p>board</p>")}, {Name: "board.png", Data: []byte{0x89, 'P'}}}})
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		qs := r.openQuestions()
		if len(qs) != 1 || qs[0].Kind != model.QuestionMockup {
			t.Fatalf("open questions = %+v, want one %s question", qs, model.QuestionMockup)
		}
		for _, want := range []string{"approve mockup board.html?", model.AttachmentPath("a1", "board.html"),
			model.AttachmentPath("a1", "board.png")} {
			if !strings.Contains(qs[0].Question, want) {
				t.Errorf("question = %q, want it to contain %q", qs[0].Question, want)
			}
		}
		r.noMerge()
	})
	t.Run("MG-13_approve_merges", func(t *testing.T) {
		r := newMockupRig(t)
		_, q := r.mockupAsked()
		answer(t, r.svc, "a1", q, "1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := r.events("a1", model.EventQuestionAnswered); len(got) != 1 || !strings.HasSuffix(got[0], owner.MockupApprove) {
			t.Errorf("question_answered = %q, want one ending in %q", got, owner.MockupApprove)
		}
	})
	t.Run("MG-13_request_changes_resumes_the_same_run_with_the_text", func(t *testing.T) {
		r := newMockupRig(t)
		run, q := r.mockupAsked()
		if _, err := r.svc.AnswerText(t.Context(), "a1", "2", "make the header blue", owner.Ref{QuestionID: q.ID}); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskRunning))
		if diff := cmp.Diff([]string{"make the header blue"}, r.rt.sent(run.Worker.Agent)); diff != "" {
			t.Errorf("prompts (-want +got):\n%s", diff)
		}
		r.noMerge()
		r.report(r.run(run.ID), mockupPR)
		r.until(func() bool { return len(r.openQuestions()) == 1 && r.task("a1").State == model.TaskNeedsOwner })
	})
	t.Run("MG-13_request_changes_without_text_is_refused", func(t *testing.T) {
		r := newMockupRig(t)
		_, q := r.mockupAsked()
		if _, err := r.svc.Answer(t.Context(), "a1", "2", owner.Ref{QuestionID: q.ID}); err == nil {
			t.Error("answer 2 without text succeeded, want an error")
		}
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
		}
	})
	t.Run("MG-13_reject_cancels_and_merges_nothing", func(t *testing.T) {
		r := newMockupRig(t)
		_, q := r.mockupAsked()
		answer(t, r.svc, "a1", q, "3")
		r.until(r.taskIn("a1", model.TaskCanceled))
		r.noMerge()
	})
	t.Run("MG-13_a_dependent_task_stays_blocked_until_approval", func(t *testing.T) {
		r := newMockupRig(t)
		_, q := r.mockupAsked()
		dep := ownerTask("b1")
		dep.After = []model.TaskID{"a1"}
		r.addTask(dep)
		r.quiet()
		if got := r.task("b1").State; got != model.TaskQueued {
			t.Errorf("b1 = %s before approval, want %s", got, model.TaskQueued)
		}
		if got := r.events("b1", model.EventRunStarted); len(got) != 0 {
			t.Errorf("b1 run_started = %q before approval, want none", got)
		}
		answer(t, r.svc, "a1", q, "1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.until(r.hasEvent("b1", model.EventRunStarted))
	})
}
