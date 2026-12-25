package sched

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// coverageLog is the failed step of a TypeScript job whose tests pass and whose coverage thresholds fail, as the
// forge hands it over from the job's own log while the rest of the run is still going.
const coverageLog = "TypeScript\tRun tests\t2026-12-13T10:00:02.1000000Z \x1b[32m Tests \x1b[39m 140 passed (140)\n" +
	"TypeScript\tRun tests\t2026-12-13T10:00:04.9000000Z \x1b[31m" + coverageErr + "\x1b[39m\n" +
	"TypeScript\tRun tests\t2026-12-13T10:00:05.2000000Z ##[error]Process completed with exit code 1.\n"

// coverageErr is the threshold failure of coverageLog.
const coverageErr = `ERROR: Coverage for branches (50%) does not meet "src/a.ts" threshold (75%)`

// errLogGone is a log endpoint that answers an error.
var errLogGone = errors.New("gh api repos/o/r/actions/jobs/77/logs: HTTP 410: logs expired")

// see SCENARIOS GH-76
func TestRedCauseText(t *testing.T) {
	parallel(t)
	for _, tc := range []struct{ name, log, want string }{
		{"coverage_threshold", coverageLog, coverageErr},
		{"test_failure", usageLog, usageAssert},
	} {
		t.Run("GH-76_the_fix_round_prompt_carries_the_"+tc.name+"_excerpt", func(t *testing.T) {
			r, _ := failuresRig(t, modelOpus, tc.log)
			text := r.redRound(r.startPR("a1", ""), 1)
			if !strings.Contains(text, tc.want) || strings.Contains(text, "\x1b") {
				t.Errorf("fix nudge = %q, want %q without ANSI codes", text, tc.want)
			}
		})
	}

	t.Run("GH-76_the_diagnosis_prompt_carries_the_coverage_excerpt", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, coverageLog)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := r.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, coverageErr) {
			t.Errorf("diagnosis prompt lacks %q:\n%s", coverageErr, got)
		}
	})

	t.Run("GH-76_the_owner_question_names_the_cause_text", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, coverageLog)
		q := r.repeatedRed(r.startScoped("a1", nil), true)
		for _, want := range []string{BreakerAsk, ErrorsLead + coverageErr} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
		}
	})

	t.Run("GH-76_an_unreadable_log_is_named_with_its_reason", func(t *testing.T) {
		r := failuresBase(t, modelOpus, "")
		r.failLog = &fakeFailLog{err: errLogGone}
		r.withOwner()
		r.start()
		q := r.repeatedRed(r.startScoped("a1", nil), true)
		for _, want := range []string{BreakerAsk, NoLogLead + errLogGone.Error()} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
		}
	})
}
