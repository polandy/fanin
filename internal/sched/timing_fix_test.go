package sched

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// see SCENARIOS QL-39
func TestQL39TimingFixRedNudgesTheWorker(t *testing.T) {
	parallel(t)
	t.Run("QL-39_a_timeout_only_diff_is_a_fix_round_with_the_reason", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.patches = []forge.FilePatch{{Path: "tests/e2e/a.spec.ts", Patch: "@@ -1 +1,2 @@\n+\ttest.slow()\n"}}
		r.gates = &fakeGates{forge: r.f, timing: true}
		r.start()
		run := r.startPR("a1", "")
		text := r.redRound(run, 1)
		for _, want := range []string{gate.TimingFixReason, "tests/e2e/a.spec.ts: test.slow()", prompt.TimingRule} {
			if !strings.Contains(text, want) {
				t.Errorf("nudge lacks %q:\n%s", want, text)
			}
		}
		if diff := cmp.Diff([]string{string(prompt.NudgeFix)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if qs, err := r.st.OpenQuestions(t.Context()); err != nil || len(qs) != 0 {
			t.Errorf("owner questions = %+v, %v; want none", qs, err)
		}
		r.noMerge()
	})
	t.Run("QL-39_the_cause_is_a_timing_fix_reason_and_a_test_red", func(t *testing.T) {
		got, err := gateReason(gate.CauseTimingFix)
		if err != nil || got != model.ReasonTimingFix {
			t.Fatalf("gateReason = %q, %v; want %q", got, err, model.ReasonTimingFix)
		}
		if c := model.ClassifyRed(got, nil, gate.TimingFixReason); c != model.RedTest {
			t.Errorf("ClassifyRed(timing_fix) = %q, want %q", c, model.RedTest)
		}
	})
}

// see SCENARIOS QL-40
func TestQL40FixTaskPromptsCarryTheTimingRule(t *testing.T) {
	for name, text := range map[string]string{"ci_hold_fix": CIFixGuide, "suspect_fix": SuspectFixGuide,
		"flaky_fix": FlakyFixText} {
		t.Run("QL-40_"+name, func(t *testing.T) {
			if !strings.Contains(text, prompt.TimingRule) {
				t.Errorf("%s lacks the timing rule:\n%s", name, text)
			}
		})
	}
}
