package prompt

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/pkg/faninmcp"
)

type workerVariant struct {
	name  string
	facts Facts
	pr    int
}

var workerVariants = []workerVariant{
	{name: "picked"},
	{name: "explicit", facts: Facts{Explicit: true}},
	{name: "continue-pr", facts: Facts{Continue: true}, pr: 42},
	{name: "continue-nopr", facts: Facts{Continue: true}},
}

func renderVariant(t *testing.T, w workerVariant) string {
	t.Helper()
	v := vars
	v.PR = w.pr
	out, err := RenderWorker(w.facts, v)
	if err != nil {
		t.Fatalf("RenderWorker(%s): %v", w.name, err)
	}
	return out
}

func TestWorkerVariants(t *testing.T) {
	t.Run("SP-7_golden_per_variant", func(t *testing.T) {
		for _, w := range workerVariants {
			t.Run(w.name, func(t *testing.T) {
				got := renderVariant(t, w)
				path := filepath.Join("testdata", "worker-variant-"+w.name+".golden.md")
				if *update {
					if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read golden: %v (run go test ./internal/prompt -update)", err)
				}
				if d := cmp.Diff(string(want), got); d != "" {
					t.Errorf("%s differs from golden (-want +got):\n%s", w.name, d)
				}
			})
		}
	})

	t.Run("SP-7_variants_differ_in_the_task_steps", func(t *testing.T) {
		const picking, issue = "pick the next open task", "`needs-owner`"
		for _, w := range workerVariants {
			out := renderVariant(t, w)
			picks := w.name == "picked"
			if got := strings.Contains(out, picking); got != picks {
				t.Errorf("%s: mentions picking a task = %v, want %v", w.name, got, picks)
			}
			if got := strings.Contains(out, "Owner decision:"); got != picks {
				t.Errorf("%s: mentions the owner-decision issue = %v, want %v", w.name, got, picks)
			}
			if got := strings.Contains(out, issue); got != picks {
				t.Errorf("%s: mentions the %s label = %v, want %v", w.name, issue, got, picks)
			}
			if got := strings.Contains(out, "Delete the finished item from the todo"); got != picks {
				t.Errorf("%s: mentions the todo = %v, want %v", w.name, got, picks)
			}
		}
	})

	t.Run("SP-7_continuation_names_branch_and_pr_state", func(t *testing.T) {
		withPR := renderVariant(t, workerVariants[2])
		for _, want := range []string{"`" + testBranch + "`", "#42", "done_pr"} {
			if !strings.Contains(withPR, want) {
				t.Errorf("continue-pr: %q missing", want)
			}
		}
		noPR := renderVariant(t, workerVariants[3])
		if !strings.Contains(noPR, "no PR yet") || strings.Contains(noPR, "#42") {
			t.Errorf("continue-nopr: want the no-PR text and no PR number, got %q", noPR)
		}
	})

	t.Run("SP-7_rules_point_to_the_tools_and_reason_classes", func(t *testing.T) {
		for _, w := range workerVariants {
			out := renderVariant(t, w)
			for _, want := range []string{"`fanin_verify`", "`fanin_ask`", "`fanin_report`", "`needs_decision`", "`needs_secret`",
				"`env_broken`", "`verify_red_outside_diff`"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: %s missing", w.name, want)
				}
			}
		}
	})

	t.Run("OA-40_prompt_names_the_routine_and_non_routine_rule", func(t *testing.T) {
		for _, w := range workerVariants {
			out := renderVariant(t, w)
			if !strings.Contains(out, "`fanin_decide`") {
				t.Errorf("%s: `fanin_decide` missing", w.name)
			}
			for _, class := range faninmcp.NonRoutineClasses {
				if !strings.Contains(out, class.Text) {
					t.Errorf("%s: non-routine class %q missing; the prompt reads faninmcp.NonRoutineClasses", w.name, class.Text)
				}
			}
		}
	})

	t.Run("SP-7_push_limits_cover_the_project_repo_only", func(t *testing.T) {
		const want = "These limits cover the project repo (`origin`) only: a step the project's own docs require in another repo"
		for _, w := range workerVariants {
			if out := renderVariant(t, w); !strings.Contains(out, want) {
				t.Errorf("%s: %q missing", w.name, want)
			}
		}
		for _, n := range []Name{WorkerGitea, WorkerGiteaAnalyze} {
			if out := mustRender(t, n, vars); !strings.Contains(out, want) {
				t.Errorf("%s: %q missing", n, want)
			}
		}
	})

	t.Run("SP-7_no_variant_mentions_a_step_fanind_does", func(t *testing.T) {
		removed := []string{"git fetch && git merge", "git merge origin/", "up to date", "PR title", "becomes the PR", "Don't wait for CI",
			"gh pr checks", "gh pr merge", "/pr-review"}
		for _, w := range workerVariants {
			out := renderVariant(t, w)
			for _, bad := range removed {
				if strings.Contains(out, bad) {
					t.Errorf("%s: still mentions %q", w.name, bad)
				}
			}
		}
	})

	t.Run("SP-7_steps_are_numbered_in_order", func(t *testing.T) {
		for _, w := range workerVariants {
			n := 0
			for _, l := range lines(renderVariant(t, w)) {
				var got int
				if _, err := fmt.Sscanf(l, "%d. ", &got); err == nil {
					n++
					if got != n {
						t.Errorf("%s: step %d numbered %d", w.name, n, got)
					}
				}
			}
			if n == 0 {
				t.Errorf("%s: no numbered step", w.name)
			}
		}
	})
}

// TestWorkerMirror covers SCENARIOS QL-4 for the worker prompt: a project with quality.mirror names it, one without
// keeps the guessing text.
func TestWorkerMirror(t *testing.T) {
	const guess = "or what CLAUDE.md names"
	t.Run("QL-4_prompt_names_the_mirror", func(t *testing.T) {
		v := vars
		v.Mirror = "make ci"
		for _, w := range workerVariants {
			out, err := RenderWorker(w.facts, v)
			if err != nil {
				t.Fatalf("RenderWorker(%s): %v", w.name, err)
			}
			if !strings.Contains(out, "`make ci`") || !strings.Contains(out, "`fanin_verify`") || strings.Contains(out, guess) {
				t.Errorf("%s: want the configured mirror and fanin_verify and no guessing, got %q", w.name, out)
			}
		}
	})
	t.Run("QL-4_no_mirror_keeps_the_text", func(t *testing.T) {
		out, err := RenderWorker(Facts{}, vars)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, guess) {
			t.Errorf("prompt without a mirror lost its text: %q", out)
		}
	})
}

func TestPRRulesInPrompt(t *testing.T) {
	t.Run("PH-13_the_worker_prompt_carries_the_rules_when_set", func(t *testing.T) {
		v := vars
		v.PRRules = "PR title must match ^feat: .+$"
		out, err := RenderWorker(Facts{Explicit: true}, v)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, PRRulesHeading+"\n"+v.PRRules) {
			t.Errorf("prompt lacks the PR rules block")
		}
	})
	t.Run("PH-13_no_rules_no_block", func(t *testing.T) {
		out, err := RenderWorker(Facts{Explicit: true}, vars)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, PRRulesHeading) {
			t.Errorf("prompt has a PR rules block without rules")
		}
	})
	t.Run("PH-10_the_hygiene_nudge_renders_the_correction", func(t *testing.T) {
		out, err := Render(NudgeHygiene, Vars{Hint: "set the title", Base: "main"})
		if err != nil || !strings.Contains(out, "set the title") {
			t.Errorf("Render = %q, %v, want the hint", out, err)
		}
	})
}

// TestScratchRule covers PM-7: every worker prompt carries the scratch rule.
func TestScratchRule(t *testing.T) {
	for _, n := range []Name{Worker, WorkerGitea} {
		t.Run("PM-7_"+string(n)+"_prompt_names_the_scratch_rule", func(t *testing.T) {
			out := mustRender(t, n, vars)
			for _, want := range []string{"never chain `rm` or `cd`", "mktemp -d", "Never `rm -rf`"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s prompt lacks %q", n, want)
				}
			}
		})
	}
}

// TestDecisionSpecRuleOA64 covers SCENARIOS OA-64: the worker writes each decision into the spec of its PR.
func TestDecisionSpecRuleOA64(t *testing.T) {
	t.Run("OA-64_the_worker_prompt_names_the_spec_rule", func(t *testing.T) {
		out, err := RenderWorker(Facts{Explicit: true}, vars)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"spec or concept document", "no decision log", "## Decisions (self)", "ADR",
			"owner answer", "Write each decision into the spec or concept document it touches, in the same PR",
			"no spec impact: <reason>", "the merge of your PR confirms it"} {
			if !strings.Contains(out, want) {
				t.Errorf("worker prompt lacks %q", want)
			}
		}
	})
}

const sizeBase = "A size limit in the task text or in the project's rules (such as 'past 600 changed lines, stop') stops unfinished work only. " +
	"Count added and removed lines against the merge base, without generated files, golden files and vendored code. "

const sizeStep = sizeBase +
	"When the work is finished and its checks are green, report `done_pr` even over the limit, and add a `## Size` section to the PR description: " +
	"the count, and one sentence why it is one piece. " +
	"When the limit is passed and work is still missing, push what you have, then report `blocked` with reason `needs_decision` and a proposed split: one line per part with its files."

const sizeStepGitea = sizeBase +
	"When the work is finished and its checks are green, finish as this prompt says even over the limit, and add a `## Size` section to the body of the commit that finishes the work, or of a new `git commit --allow-empty` commit, never by amending or rebasing: " +
	"the count, and one sentence why it is one piece. " +
	"When the limit is passed and work is still missing, push what you have, then end with `BLOCKED: <reason>` and a proposed split: each part with its files."

const sizeStepOC = sizeBase +
	"When the work is finished and its checks are green, finish as this prompt says even over the limit, and add a `## Size` section to the body of the commit that finishes the work, or of a new `git commit --allow-empty` commit, never by amending or rebasing: " +
	"the count, and one sentence why it is one piece. " +
	"When the limit is passed and work is still missing, commit what you have, then end with `BLOCKED: <reason>` and a proposed split: each part with its files."

// sizeSteps is the size step each worker prompt carries: only the GitHub worker opens a PR and reports.
var sizeSteps = map[Name]string{Worker: sizeStep, WorkerGitea: sizeStepGitea, WorkerOC: sizeStepOC}

// sizeLine returns the line of a prompt that holds the size step.
func sizeLine(t *testing.T, prompt string) string {
	t.Helper()
	for _, l := range strings.Split(prompt, "\n") {
		if strings.Contains(l, "A size limit in the task text") {
			return l
		}
	}
	t.Fatalf("prompt has no size step")
	return ""
}

// TestSizeStep covers WI-6: each worker prompt carries its size step once, and no other prompt does.
func TestSizeStep(t *testing.T) {
	t.Run("WI-6_the_three_worker_prompts_carry_the_size_step_once", func(t *testing.T) {
		for n, want := range sizeSteps {
			if got := strings.Count(mustRender(t, n, vars), want); got != 1 {
				t.Errorf("%s prompt has its size step %d times, want 1", n, got)
			}
		}
		for _, w := range workerVariants {
			if got := strings.Count(renderVariant(t, w), sizeStep); got != 1 {
				t.Errorf("variant %s has the size step %d times, want 1", w.name, got)
			}
		}
	})
	t.Run("WI-6_gitea_and_opencode_name_no_action_they_lack", func(t *testing.T) {
		for _, n := range []Name{WorkerGitea, WorkerOC} {
			out := sizeLine(t, mustRender(t, n, vars))
			if !strings.Contains(out, "git commit --allow-empty") {
				t.Fatalf("%s prompt lacks the size step", n)
			}
			for _, bad := range []string{"first commit", "report `done_pr`", "PR description", "report `blocked`"} {
				if strings.Contains(out, bad) {
					t.Errorf("%s prompt names %q, which that worker cannot do", n, bad)
				}
			}
		}
		if out := sizeLine(t, mustRender(t, WorkerOC, vars)); strings.Contains(out, "push what you have") {
			t.Errorf("opencode prompt tells a worker without network to push")
		}
	})
	t.Run("WI-6_the_analysis_prompts_and_nudges_do_not", func(t *testing.T) {
		for _, n := range append([]Name{WorkerAnalyze, WorkerGiteaAnalyze}, Nudges...) {
			out := mustRender(t, n, vars)
			if out == "" {
				t.Fatalf("%s rendered empty", n)
			}
			if strings.Contains(out, "A size limit in the task text") {
				t.Errorf("%s carries the size step", n)
			}
		}
	})
	t.Run("WI-6_a_task_text_with_a_stop_line_still_renders_the_step_after_it_unchanged", func(t *testing.T) {
		stop := "Size: past 600 changed lines, stop and report blocked."
		v := vars
		v.Hint = stop
		for n, want := range sizeSteps {
			out := mustRender(t, n, v)
			if !strings.Contains(out, stop) {
				t.Errorf("%s prompt lacks the task's stop line", n)
			}
			if got := strings.Count(out, want); got != 1 {
				t.Errorf("%s prompt has its size step %d times with a stop line, want 1", n, got)
			}
		}
	})
}
