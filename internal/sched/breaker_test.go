package sched

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// causePR is a red PR on a new head whose one failed check is check.
func causePR(check string, n int) forge.PR {
	pr := headed(redPR(), fmt.Sprintf("head%d", n))
	pr.Checks[0].Name = check
	return pr
}

// causeRound answers a red PR failing check on a new head and runs redRound.
func (r *mergeRig) causeRound(run model.Run, n int, check string) string {
	r.t.Helper()
	r.f.answer(causePR(check, n))
	return r.redRound(run, n)
}

// see SCENARIOS GH-33
func TestRedCauseBreaker(t *testing.T) {
	t.Run("GH-33_the_same_red_test_twice_starts_one_diagnosis_run_and_no_second_nudge", func(t *testing.T) {
		r := diagnosisRig(t, modelOpus)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := r.startSpec(AgentName("a1", 2)).Model; got != modelOpus {
			t.Errorf("diagnosis run model = %q, want %q", got, modelOpus)
		}
		if prompt := r.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(prompt, "TestX") {
			t.Errorf("diagnosis prompt lacks the failure analysis:\n%s", prompt)
		}
		want := []string{string(prompt.NudgeFix), DiagnosisDetail}
		if diff := cmp.Diff(want, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{BreakerDiagnosisDetail + "TestX"}, r.events("a1", model.EventBreakerOpened)); diff != "" {
			t.Errorf("breaker_opened (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-33_the_same_red_test_a_third_time_pauses_with_a_question", func(t *testing.T) {
		r := diagnosisRig(t, modelOpus)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		next := RunID("a1", 2)
		r.until(r.runIn(next, model.RunWorking))
		run2 := r.run(next)
		r.f.answer(causePR("TestX", 3))
		r.report(run2, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if diff := cmp.Diff([]string{BreakerDiagnosisDetail + "TestX", BreakerPausedDetail + "TestX"},
			r.events("a1", model.EventBreakerOpened)); diff != "" {
			t.Errorf("breaker_opened (-want +got):\n%s", diff)
		}
		if n := len(r.events("a1", model.EventAutoAnswered)); n != 0 {
			t.Errorf("auto_answered = %d, want none", n)
		}
		if got := r.events("a1", model.EventWorkerNudged); slices.Contains(got[1:], string(prompt.NudgeFix)) {
			t.Errorf("nudges = %v, want no fix nudge after the diagnosis run", got)
		}
	})

	t.Run("GH-33_a_cause_that_never_returns_goes_the_normal_nudge_path", func(t *testing.T) {
		r := diagnosisRig(t, modelOpus)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestA")
		r.causeRound(run, 2, "TestB")
		if got := r.events("a1", model.EventBreakerOpened); len(got) != 0 {
			t.Errorf("breaker_opened = %v, want none", got)
		}
	})

	t.Run("GH-33_without_an_upgrade_model_the_repeat_goes_to_the_owner", func(t *testing.T) {
		r := diagnosisRig(t, "")
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if diff := cmp.Diff([]string{BreakerPausedDetail + "TestX"}, r.events("a1", model.EventBreakerOpened)); diff != "" {
			t.Errorf("breaker_opened (-want +got):\n%s", diff)
		}
	})
}
