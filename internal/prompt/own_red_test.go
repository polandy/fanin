package prompt

import (
	"strings"
	"testing"
)

func TestOwnRedPrompts(t *testing.T) {
	t.Run("BR-18_the_worker_is_told_that_a_red_its_change_caused_is_its_own", func(t *testing.T) {
		out := mustRender(t, Worker, vars)
		for _, want := range []string{"is caused by your change, also when the failing test is not in your diff",
			"never a check your own change turned red"} {
			if !strings.Contains(out, want) {
				t.Errorf("worker prompt lacks %q", want)
			}
		}
	})
	t.Run("BR-18_the_own_red_nudge_names_the_test_and_the_base", func(t *testing.T) {
		v := vars
		v.Base, v.Hint = "trunk", "tests/e2e/a.spec.ts"
		out := mustRender(t, NudgeOwnRed, v)
		for _, want := range []string{"`trunk`", "`tests/e2e/a.spec.ts`", "`done_pr`"} {
			if !strings.Contains(out, want) {
				t.Errorf("nudge %q lacks %q", out, want)
			}
		}
	})
}

func TestReserveGapPrompt(t *testing.T) {
	t.Run("CH-117_the_reserve_gap_nudge_names_the_missing_number_and_the_base", func(t *testing.T) {
		v := vars
		v.Base, v.Hint = "trunk", "0105"
		out := mustRender(t, NudgeReserveGap, v)
		for _, want := range []string{"`0105`", "`origin/trunk`", "`fanin_verify`"} {
			if !strings.Contains(out, want) {
				t.Errorf("nudge %q lacks %q", out, want)
			}
		}
	})
}
