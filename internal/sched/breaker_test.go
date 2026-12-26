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

// stepLog is a failed CI log of job TestX whose one failing step prints line.
func stepLog(step, line string) string {
	return "TestX\t" + step + "\t2026-12-07T09:00:00Z " + line + "\n"
}

// formatLog and psalmLog are two unrelated failures of the one job TestX.
var (
	formatLog = stepLog("PHP CS Fixer", "##[error]Process completed with exit code 8.")
	psalmLog  = stepLog("Psalm", "ERROR: DeprecatedMethod - tests/FooTest.php:12:5 - bar() is deprecated")
)

// setLog changes the failed CI log the next gate read sees.
func (f *fakeFailLog) setLog(log string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = log
}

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
	parallel(t)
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

	t.Run("GH-33_two_failing_steps_of_one_job_are_two_causes_and_trip_no_breaker", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, formatLog)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.failLog.(*fakeFailLog).setLog(psalmLog)
		r.causeRound(run, 2, "TestX")
		if got := r.events("a1", model.EventBreakerOpened); len(got) != 0 {
			t.Errorf("breaker_opened = %v, want none", got)
		}
		want := []string{string(prompt.NudgeFix), string(prompt.NudgeFix)}
		if diff := cmp.Diff(want, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-33_the_same_step_and_error_on_two_heads_opens_the_breaker_and_the_question_names_them", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, psalmLog)
		q := r.repeatedRed(r.startPR("a1", ""), true)
		const key = "TestX / Psalm: ERROR: DeprecatedMethod - tests/FooTest.php:12:5 - bar() is deprecated"
		want := []string{BreakerDiagnosisDetail + key, BreakerPausedDetail + key}
		if diff := cmp.Diff(want, r.events("a1", model.EventBreakerOpened)); diff != "" {
			t.Errorf("breaker_opened (-want +got):\n%s", diff)
		}
		if !strings.Contains(q.Question, key) {
			t.Errorf("question = %q, want the step and error %q", q.Question, key)
		}
	})

	t.Run("GH-33_a_log_without_the_job_keeps_the_check_name_key", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		r.toOwner(r.startPR("a1", ""), true)
		want := []string{BreakerDiagnosisDetail + "TestX", BreakerPausedDetail + "TestX"}
		if diff := cmp.Diff(want, r.events("a1", model.EventBreakerOpened)); diff != "" {
			t.Errorf("breaker_opened (-want +got):\n%s", diff)
		}
	})
}
