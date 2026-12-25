package sched

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// usageLog is a red phpunit job: one usage assertion in tests/Unit/CliTest.php fails.
const usageLog = "test\tphpunit\t2026-12-07T09:00:00Z 1) Tests\\Unit\\CliTest::testUsage\n" +
	"test\tphpunit\t2026-12-07T09:00:00Z Failed asserting that two strings are identical.\n" +
	"test\tphpunit\t2026-12-07T09:00:00Z -'Usage: honeycomb'\n" +
	"test\tphpunit\t2026-12-07T09:00:00Z +'usage: honeycomb'\n" +
	"test\tphpunit\t2026-12-07T09:00:00Z tests/Unit/CliTest.php:42\n" +
	"test\tphpunit\t2026-12-07T09:00:00Z FAILURES!\n"

// usageAssert is the actual line of usageLog's failing assertion.
const usageAssert = "+'usage: honeycomb'"

// usageTest is the failing test of usageLog; testsDir is the scope that holds it.
const usageTest, testsDir = `Tests\Unit\CliTest::testUsage`, "tests/"

// lintLog is a red lint job that names no test.
const lintLog = "lint\tgolangci-lint\t2026-12-07T09:00:00Z internal/x/x.go:3:2: unused variable y (unused)\n"

// longLog is usageLog with three failing tests whose assertion lines run near the digest's line bound.
var longLog = func() string {
	var b strings.Builder
	for i := range 3 {
		fmt.Fprintf(&b, "test\tphpunit\t2026-12-07T09:00:00Z %d) %s%d\n", i+1, usageTest, i)
		fmt.Fprintf(&b, "test\tphpunit\t2026-12-07T09:00:00Z +'%s'\n", strings.Repeat("usage ", 30))
		b.WriteString("test\tphpunit\t2026-12-07T09:00:00Z tests/Unit/CliTest.php:42\n")
	}
	return b.String() + "test\tphpunit\t2026-12-07T09:00:00Z FAILURES!\n"
}()

// failuresRig is diagnosisRig with an owner service, a green base and a failed CI log that answers log.
func failuresRig(t *testing.T, upgrade, log string) (*mergeRig, *owner.Service) {
	t.Helper()
	r := failuresBase(t, upgrade, log)
	svc := r.withOwner()
	r.start()
	return r, svc
}

// failuresBase is failuresRig before its start, without an owner service.
func failuresBase(t *testing.T, upgrade, log string) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	p := &cfg.Projects[0]
	p.Budgets.FixRoundsPerRun = 4
	p.Budgets.MaxRunsPerTask = 4
	p.ModelRules = config.ModelRules{Upgrade: upgrade}
	r := prRig(t, cfg, redPR())
	r.failLog = &fakeFailLog{log: log}
	r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
	return r
}

// repeatedRed drives a1 to the breaker's owner question; pushed says whether the diagnosis run reports a new head.
func (r *mergeRig) repeatedRed(run model.Run, pushed bool) model.OwnerQuestion {
	r.t.Helper()
	r.toOwner(run, pushed)
	return r.stuckQuestion("a1")
}

// toOwner drives a1 through a fix round and the diagnosis run until the breaker moves it to needs_owner.
func (r *mergeRig) toOwner(run model.Run, pushed bool) {
	r.t.Helper()
	r.causeRound(run, 1, "TestX")
	r.f.answer(causePR("TestX", 2))
	r.report(run, donePR)
	next := RunID("a1", 2)
	r.until(r.runIn(next, model.RunWorking))
	run2 := r.run(next)
	if !pushed {
		r.f.answer(causePR("TestX", 2))
		r.redRound(run2, 1)
	}
	r.f.answer(causePR("TestX", 3))
	r.report(run2, donePR)
	r.until(r.taskIn("a1", model.TaskNeedsOwner))
}

// see SCENARIOS GH-53
func TestRepeatedRedFailures(t *testing.T) {
	parallel(t)
	t.Run("GH-53_the_fix_round_prompt_carries_the_assertion_lines", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		text := r.redRound(r.startPR("a1", ""), 1)
		for _, want := range []string{usageTest, usageAssert} {
			if !strings.Contains(text, want) {
				t.Errorf("fix nudge = %q, want %q", text, want)
			}
		}
	})

	t.Run("GH-53_the_diagnosis_prompt_carries_the_failing_tests_and_assertions", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		got := r.startSpec(AgentName("a1", 2)).Prompt
		for _, want := range []string{usageTest, usageAssert} {
			if !strings.Contains(got, want) {
				t.Errorf("diagnosis prompt lacks %q:\n%s", want, got)
			}
		}
	})

	t.Run("GH-53_an_in_scope_test_failure_recommends_resume_with_the_failures", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		q := r.repeatedRed(r.startScoped("a1", []string{testsDir, "src/"}), true)
		if got := q.Options[q.Recommended].Label; got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
		for _, want := range []string{BreakerAsk, usageTest, usageAssert} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
		}
		if strings.Contains(q.Question, DiagnosisFailedNote) {
			t.Errorf("question = %q names a failed diagnosis, but the diagnosis run pushed", q.Question)
		}
		if q.Cause == model.StopTransient {
			t.Error("question is retryable; fanin must not auto-answer it")
		}
	})

	t.Run("GH-53_a_task_without_a_scope_counts_every_test_as_its_own", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		q := r.repeatedRed(r.startScoped("a1", nil), true)
		if got := q.Options[q.Recommended].Label; got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
	})

	t.Run("GH-53_the_resumed_run_carries_the_failures", func(t *testing.T) {
		r, svc := failuresRig(t, modelOpus, usageLog)
		q := r.repeatedRed(r.startScoped("a1", []string{testsDir}), true)
		answer(t, svc, "a1", q, strconv.Itoa(q.Recommended+1))
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		if got := r.startSpec(AgentName("a1", 3)).Prompt; !strings.Contains(got, usageAssert) {
			t.Errorf("resumed prompt lacks %q:\n%s", usageAssert, got)
		}
	})

	t.Run("GH-53_a_diagnosis_run_without_a_push_is_named_a_failed_diagnosis", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		q := r.repeatedRed(r.startScoped("a1", []string{testsDir}), false)
		if !strings.Contains(q.Question, DiagnosisFailedNote) {
			t.Errorf("question = %q, want %q", q.Question, DiagnosisFailedNote)
		}
	})

	t.Run("GH-53_the_owner_note_stays_within_the_field_cap_and_keeps_the_failing_tests", func(t *testing.T) {
		r := failuresBase(t, modelOpus, longLog)
		r.start()
		r.toOwner(r.startScoped("a1", []string{testsDir}), true)
		r.until(func() bool { return len(r.nt.sent()) > 0 })
		got := r.nt.sent()[0].Text
		if n := utf8.RuneCountInString(got); n > model.FieldCap {
			t.Errorf("owner note = %d characters, want at most %d: %q", n, model.FieldCap, got)
		}
		for _, want := range []string{BreakerAsk, FailingLead + usageTest + "0"} {
			if !strings.Contains(got, want) {
				t.Errorf("owner note = %q, want %q", got, want)
			}
		}
	})

	for _, tc := range []struct{ name, log string }{
		{"a_failure_outside_the_scope_still_recommends_resume", usageLog},
		{"a_failure_without_test_names_still_recommends_resume", lintLog},
	} {
		t.Run("GH-53_"+tc.name, func(t *testing.T) {
			r, _ := failuresRig(t, modelOpus, tc.log)
			q := r.repeatedRed(r.startScoped("a1", []string{docsGlob}), true)
			if got := q.Options[q.Recommended].Label; got != owner.StuckResume {
				t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
			}
		})
	}
}
