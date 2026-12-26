package sched

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// buildLintLog is a red build step whose lint finding sits in internal/x/x.go.
const buildLintLog = "build\tgolangci-lint\t2026-12-07T09:00:00Z internal/x/x.go:3:2: unused variable y (unused)\n"

// infraLog is a red step that names no file and no test.
const infraLog = "build\tsetup\t2026-12-07T09:00:00Z Error: connect ETIMEDOUT registry.example.test:443\n"

// repeatedAsk drives a1 to the owner question of the same red check on the same head after a fix round.
func repeatedAsk(t *testing.T, log string) model.OwnerQuestion {
	t.Helper()
	r := prRig(t, mergeConfig(), buildRedPR("h1"))
	r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
	r.failLog = &fakeFailLog{log: log}
	r.f.files = []string{"internal/x/x.go"}
	r.withOwner()
	r.start()
	_, run2 := r.repeatRun(r.reportEdited)
	r.nudgedWith(run2, 1)
	r.reportEdited(run2)
	r.until(r.taskIn("a1", model.TaskNeedsOwner))
	return r.stuckQuestion("a1")
}

// see SCENARIOS GH-77
func TestRepeatedRedRecommendation(t *testing.T) {
	parallel(t)
	t.Run("GH-77_a_lint_red_in_the_diff_recommends_resume_and_quotes_the_failing_line", func(t *testing.T) {
		q := repeatedAsk(t, buildLintLog)
		if got := q.Options[q.Recommended].Label; got != owner.StuckResume {
			t.Errorf("recommended = %q, want %q", got, owner.StuckResume)
		}
		for _, want := range []string{RepeatRedAsk, StepLead + "build / golangci-lint", "unused variable y"} {
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
		}
	})

	t.Run("GH-77_a_repeated_infra_red_recommends_retry_gate_never_cancel", func(t *testing.T) {
		q := repeatedAsk(t, infraLog)
		if got := q.Options[q.Recommended].Label; got != owner.StuckRetryGate {
			t.Errorf("recommended = %q, want %q", got, owner.StuckRetryGate)
		}
		if want := StepLead + "build / setup: "; !strings.Contains(q.Question, want) {
			t.Errorf("question = %q, want %q", q.Question, want)
		}
	})
}
