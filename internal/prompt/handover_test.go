package prompt

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const testRedHint = "#42 RED"

func TestNudges(t *testing.T) {
	t.Run("AW-10_AW-11_every_nudge_renders_and_names_the_report_tool", func(t *testing.T) {
		for _, n := range Nudges {
			out := mustRender(t, n, Vars{Repo: testRepo, Base: testBase})
			if strings.Contains(out, "{{") {
				t.Errorf("%s: placeholder left in %q", n, out)
			}
			if n == NudgeFix || n == NudgeReview || n == NudgeVerify || n == NudgeConflict || n == NudgeRegate {
				continue
			}
			if !strings.Contains(out, "fanin_report") {
				t.Errorf("%s: lacks fanin_report: %q", n, out)
			}
		}
	})

	t.Run("AW-11_secure_nudge_asks_for_a_push", func(t *testing.T) {
		if out := mustRender(t, NudgeSecure, Vars{}); !strings.Contains(out, "Push them") {
			t.Errorf("secure nudge = %q, want it to ask for a push", out)
		}
	})

	t.Run("CF-1_conflict_nudge_merges_the_base_and_never_plain_force_pushes", func(t *testing.T) {
		out := mustRender(t, NudgeConflict, Vars{Base: testBase, Hint: "#42 RED: CONFLICTING"})
		for _, want := range []string{"origin/" + testBase, "--force-with-lease", "#42 RED: CONFLICTING"} {
			if !strings.Contains(out, want) {
				t.Errorf("conflict nudge = %q, want %q", out, want)
			}
		}
	})

	t.Run("GH-9_the_fix_nudge_carries_the_failed_step_log_in_a_fence_the_log_cannot_close", func(t *testing.T) {
		log := "--- FAIL: TestX\n```\nboom"
		out := mustRender(t, NudgeFix, Vars{Hint: "#42 RED: failed: ci FAILURE", Log: log})
		if !strings.Contains(out, "````\n"+log+"\n````") || !strings.Contains(out, testRedHint) {
			t.Errorf("fix nudge = %q, want the reasons and the log in a four-backtick fence", out)
		}
		if out := mustRender(t, NudgeFix, Vars{Hint: testRedHint}); strings.Contains(out, "```") {
			t.Errorf("fix nudge without a log = %q, want no fence", out)
		}
	})

	t.Run("GH-71_the_fix_nudge_carries_the_lint_findings_and_the_instruction", func(t *testing.T) {
		lint := "a.go:3:1: use X instead (r1)"
		out := mustRender(t, NudgeFix, Vars{Hint: testRedHint, Lint: lint})
		if !strings.Contains(out, "```\n"+lint+"\n```") || !strings.Contains(out, LintInstruction) {
			t.Errorf("fix nudge = %q, want the findings in a fence and %q", out, LintInstruction)
		}
		if out := mustRender(t, NudgeFix, Vars{Hint: testRedHint}); strings.Contains(out, LintInstruction) {
			t.Errorf("fix nudge without findings = %q, want no instruction", out)
		}
	})

	t.Run("GH-9_GH-10_fix_and_review_nudges_carry_the_reasons", func(t *testing.T) {
		for _, n := range []Name{NudgeFix, NudgeReview} {
			if out := mustRender(t, n, Vars{Hint: "#42 RED: failed: ci FAILURE"}); !strings.Contains(out,
				"#42 RED: failed: ci FAILURE") {
				t.Errorf("%s = %q, want the reasons", n, out)
			}
		}
	})
}

func TestHandover(t *testing.T) {
	t.Run("AW-59_the_last_merge_findings_get_their_own_section_and_an_empty_one_none", func(t *testing.T) {
		with := Handover{FromRun: 1, Merge: "merge commit abc1234: drops internal/x.go"}.Markdown()
		if !strings.Contains(with, "### Last merge commit\n\n```text\nmerge commit abc1234: drops internal/x.go\n```\n\n### Review findings") {
			t.Errorf("handover = %q, want the merge section before the review findings", with)
		}
		if without := (Handover{FromRun: 1}).Markdown(); strings.Contains(without, "Last merge commit") {
			t.Errorf("handover = %q, want no merge section", without)
		}
	})

	t.Run("C-BUDGET_AW-35_full_handover_in_the_fixed_format", func(t *testing.T) {
		h := Handover{FromRun: 2, Reason: "token budget spent: 3000000 of 3000000 billable-weighted tokens", State: "tests green",
			Open: []string{"PR #7 is open; carry it on instead of opening a new one."}, Branch: "feat/parser",
			Worktree: "/r/repo-7-parser", Errors: []string{"run t1-run-1: stalled: quiet"}, Tail: "$ make test\nok\n",
			Commits: []string{"abc1234 parse the header"}, DiffStat: " parse.go | 3 ++-\n 1 file changed",
			PR: []string{"PR #7: OPEN, head abc1234", "ci: failure"}, Review: "Blockers\n- parse.go:3 drops the error",
			FailedStep: "verify step `test`: fail"}
		want := "## Handover from run 2\n\n" +
			"Run 2 of this task ended: token budget spent: 3000000 of 3000000 billable-weighted tokens. You are its fresh run: carry " +
			"on from this state on the same branch and do not start over.\n\n" +
			"### State\n\ntests green\n\n" +
			"### Open\n\n- PR #7 is open; carry it on instead of opening a new one.\n\n" +
			"### Answers of the owner\n\n" + NoAnswers + "\n\n" +
			"### Branch\n\n`feat/parser`\n\n" +
			"### Commits\n\n- abc1234 parse the header\n\n```text\n parse.go | 3 ++-\n 1 file changed\n```\n\n" +
			"### Pull request\n\n- PR #7: OPEN, head abc1234\n- ci: failure\n\n" +
			"### Review findings\n\n```text\nBlockers\n- parse.go:3 drops the error\n```\n\n" +
			"### Last failing step\n\nverify step `test`: fail\n\n" +
			"### Worktree\n\n`/r/repo-7-parser`\n\n" +
			"### Last errors\n\n- run t1-run-1: stalled: quiet\n\n" +
			"### Tail\n\n```text\n$ make test\nok\n```\n"
		if d := cmp.Diff(want, h.Markdown()); d != "" {
			t.Errorf("handover (-want +got):\n%s", d)
		}
	})

	t.Run("C-BUDGET_empty_sections_say_so", func(t *testing.T) {
		out := Handover{FromRun: 1, Reason: "context 80% full"}.Markdown()
		for _, want := range []string{NoState, "- " + NoneOpen, NoBranch, NoWorktree, "- " + NoErrors, "### Tail\n\n" + NoTail,
			"### Commits\n\n- " + NoCommits, "### Pull request\n\n- " + NoPR, "### Review findings\n\n" + NoReview,
			"### Last failing step\n\n" + NoFailedStep} {
			if !strings.Contains(out, want) {
				t.Errorf("handover lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("AW-70_the_answers_section_follows_open_and_says_an_answered_question_is_settled", func(t *testing.T) {
		with := Handover{FromRun: 1, Answers: []string{"q → a"}}.Markdown()
		if !strings.Contains(with, "### Answers of the owner\n\n"+AnswersSettled+"\n\n- q → a\n\n### Branch") ||
			strings.Index(with, "### Open") > strings.Index(with, "### Answers of the owner") {
			t.Errorf("handover = %q, want the answers after Open", with)
		}
		if without := (Handover{FromRun: 1}).Markdown(); !strings.Contains(without, "### Answers of the owner\n\n"+NoAnswers+"\n\n### Branch") {
			t.Errorf("handover = %q, want the no-answers text", without)
		}
	})

	t.Run("C-BUDGET_tail_cannot_close_its_fence", func(t *testing.T) {
		out := Handover{FromRun: 1, Reason: "r", Tail: "a ```` b"}.Markdown()
		if !strings.Contains(out, "`````text\na ```` b\n`````\n") {
			t.Errorf("tail fence too short:\n%s", out)
		}
	})

	t.Run("C-BUDGET_handover_is_appended_literally", func(t *testing.T) {
		ho := Handover{FromRun: 1, Reason: "r", State: "{{REPO}} {{INCLUDE:owner-input}}"}.Markdown()
		v := vars
		v.Handover = ho
		out := mustRender(t, Worker, v)
		base := mustRender(t, Worker, vars)
		if want := base + "\n" + ho; out != want {
			t.Errorf("prompt with handover (-want +got):\n%s", cmp.Diff(want, out))
		}
	})
}
