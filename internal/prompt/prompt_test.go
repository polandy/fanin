package prompt

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/pkg/faninmcp"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const fixtureTemplate = "templates/x.md"

// scopeAskSentence is the worker prompt's rule for a file outside the task's scope (SCENARIOS SC-8).
const scopeAskSentence = "A file outside the task's `allowed_paths` is requested with a `fanin_ask` scope question " +
	"whose `widen_paths` names the exact files, never with `blocked`."

// The repository path and base branch the tests render with.
const (
	testRepo = "/r/repo"
	testBase = "main"
)

// The prepared worktree and branch the tests render with.
const (
	testWorktree = "/r/repo-7-fix-it"
	testBranch   = "fix/7-fix-it"
)

var vars = Vars{Repo: testRepo, Base: testBase, Hint: "fix it", Worktree: testWorktree, Branch: testBranch, NonRoutine: faninmcp.NonRoutineText()}

func mustRender(t *testing.T, n Name, v Vars) string {
	t.Helper()
	out, err := Render(n, v)
	if err != nil {
		t.Fatalf("Render(%s): %v", n, err)
	}
	return out
}

func lines(s string) []string { return strings.Split(strings.TrimRight(s, "\n"), "\n") }

func TestPrompt(t *testing.T) {
	t.Run("SP-7_placeholders_filled_and_no_include_left", func(t *testing.T) {
		for _, n := range Names {
			out := mustRender(t, n, vars)
			if strings.Contains(out, "{{") {
				t.Errorf("%s: placeholder left in %q", n, out)
			}
			for _, want := range []string{vars.Repo, vars.Hint} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: %q missing", n, want)
				}
			}
		}
	})

	t.Run("SP-12_the_worker_works_in_the_prepared_worktree_and_branch", func(t *testing.T) {
		for _, n := range []Name{Worker, WorkerGitea, WorkerAnalyze, WorkerGiteaAnalyze} {
			out := mustRender(t, n, vars)
			for _, want := range []string{"`" + testWorktree + "`", "`" + testBranch + "`"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: %q missing", n, want)
				}
			}
			for _, stale := range []string{"worktree beside the checkout", "on a new branch"} {
				if strings.Contains(out, stale) {
					t.Errorf("%s: still asks the worker to make its own worktree: %q", n, stale)
				}
			}
		}
	})

	t.Run("GD-6_the_worker_is_told_the_lease_push_with_its_own_refspec", func(t *testing.T) {
		for _, n := range []Name{Worker, WorkerGitea} {
			out := mustRender(t, n, vars)
			for _, want := range []string{"`git push --force-with-lease origin " + testBranch + "`", "rebase your own branch"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: %q missing", n, want)
				}
			}
			if strings.Contains(out, "`git push --force-with-lease`") {
				t.Errorf("%s: still shows the lease push without a refspec, which the guard denies", n)
			}
		}
	})

	t.Run("SP-7_hint_is_literal", func(t *testing.T) {
		hint := `a & b | \1 {{REPO}} {{INCLUDE:owner-input}} $x`
		out := mustRender(t, Worker, Vars{Repo: testRepo, Base: testBase, Hint: hint, NonRoutine: faninmcp.NonRoutineText()})
		if !strings.Contains(out, "(may be empty): "+hint+"\n") {
			t.Errorf("hint changed in %q", out)
		}
		if got := strings.Count(out, "Owner input (owner rule)"); got != 1 {
			t.Errorf("owner-input part %d times, want 1 (hint was expanded)", got)
		}
	})

	t.Run("SP-7_missing_part_fails", func(t *testing.T) {
		fsys := fstest.MapFS{fixtureTemplate: {Data: []byte("x\n{{INCLUDE:nope}}\n")}}
		out, err := render(fsys, "x", vars)
		if !errors.Is(err, ErrTemplate) || !errors.Is(err, fs.ErrNotExist) || out != "" {
			t.Errorf("render = %q, %v; want ErrTemplate wrapping ErrNotExist and no output", out, err)
		}
		if !strings.Contains(err.Error(), "nope") {
			t.Errorf("error %q does not name the part", err)
		}
	})

	t.Run("SP-7_missing_template_fails", func(t *testing.T) {
		out, err := Render("absent", vars)
		if !errors.Is(err, ErrTemplate) || out != "" {
			t.Errorf("Render = %q, %v; want ErrTemplate", out, err)
		}
	})

	t.Run("SP-7_unknown_placeholder_fails", func(t *testing.T) {
		fsys := fstest.MapFS{fixtureTemplate: {Data: []byte("x {{HOST}}\n")}}
		if _, err := render(fsys, "x", vars); !errors.Is(err, ErrPlaceholder) {
			t.Errorf("render err = %v, want ErrPlaceholder", err)
		}
	})

	t.Run("SP-7_include_cycle_fails", func(t *testing.T) {
		fsys := fstest.MapFS{
			fixtureTemplate:        {Data: []byte("{{INCLUDE:a}}\n")},
			"templates/parts/a.md": {Data: []byte("{{INCLUDE:a}}\n")},
		}
		if _, err := render(fsys, "x", vars); !errors.Is(err, ErrTemplate) {
			t.Errorf("render err = %v, want ErrTemplate", err)
		}
	})

	t.Run("SP-7_report_instruction_once_before_format_line", func(t *testing.T) {
		for _, n := range Names {
			l := lines(mustRender(t, n, vars))
			if len(l) < 3 {
				t.Fatalf("%s: only %d lines", n, len(l))
			}
			instr, format := l[len(l)-2], l[len(l)-1]
			if !strings.Contains(instr, "`"+faninmcp.ToolReport+"`") || !strings.HasSuffix(instr, "nothing else:") {
				t.Errorf("%s: line before the format line = %q, want the %s instruction", n, instr, faninmcp.ToolReport)
			}
			if !strings.HasPrefix(format, "`") {
				t.Errorf("%s: last line %q is not the format line", n, format)
			}
			if got := strings.Count(strings.Join(l, "\n"), faninmcp.ToolReport); got != 1 {
				t.Errorf("%s: %s appears %d times, want 1", n, faninmcp.ToolReport, got)
			}
		}
	})

	t.Run("OC-15_the_worker_runs_no_review_of_its_own", func(t *testing.T) {
		for _, n := range []Name{Worker, WorkerAnalyze, WorkerGitea, WorkerGiteaAnalyze, WorkerOC} {
			if out := mustRender(t, n, vars); strings.Contains(out, "/pr-review") {
				t.Errorf("%s asks for /pr-review; fanind's review is the only one per head:\n%s", n, out)
			}
		}
		if out := mustRender(t, Worker, vars); !strings.Contains(out, "Run no review yourself") {
			t.Errorf("worker prompt does not say fanind reviews the head:\n%s", out)
		}
	})

	t.Run("AF-4_the_analysis_prompts_ask_for_one_file_result_and_no_repo_output", func(t *testing.T) {
		for _, n := range []Name{WorkerAnalyze, WorkerGiteaAnalyze} {
			out := mustRender(t, n, vars)
			for _, want := range []string{"`file`", "HTML", "DONE FILE"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: %q missing", n, want)
				}
			}
			for _, stale := range []string{"DONE PR", "open a PR"} {
				if strings.Contains(out, stale) {
					t.Errorf("%s: still asks for a repo result: %q", n, stale)
				}
			}
		}
	})

	t.Run("AF-9_the_GitHub_worker_hosts_PR_images_through_fanind", func(t *testing.T) {
		out := mustRender(t, Worker, vars)
		for _, want := range []string{"`fanin_pr_images`", "never go through `git push`", "assets/pr-<n>-<slug>"} {
			if !strings.Contains(out, want) {
				t.Errorf("worker prompt: %q missing", want)
			}
		}
		if out := mustRender(t, WorkerGitea, vars); strings.Contains(out, "fanin_pr_images") {
			t.Error("the Gitea prompt names fanin_pr_images, which Gitea forges do not host")
		}
	})

	t.Run("SP-7_parts_included_once", func(t *testing.T) {
		herdr := "run `herdr`"
		for n, want := range map[Name]int{Worker: 1, WorkerAnalyze: 1, WorkerOC: 0, WorkerGitea: 1, WorkerGiteaAnalyze: 1} {
			if got := strings.Count(mustRender(t, n, vars), herdr); got != want {
				t.Errorf("%s: %q appears %d times, want %d", n, herdr, got, want)
			}
		}
	})

	t.Run("GH-60_a_red_PR_nudge_asks_only_for_a_push_and_no_report", func(t *testing.T) {
		for _, n := range []Name{NudgeFix, NudgeReview, NudgeVerify, NudgeConflict, NudgeRegate} {
			out := mustRender(t, n, vars)
			for _, banned := range []string{"done_pr", "fanin_report", "fanin report"} {
				if strings.Contains(out, banned) {
					t.Errorf("%s = %q, must not mention %q", n, out, banned)
				}
			}
			if !strings.Contains(out, "Push") && !strings.Contains(out, "push") {
				t.Errorf("%s = %q, want it to ask for a push", n, out)
			}
		}
	})

	t.Run("SP-7_golden", func(t *testing.T) {
		for _, n := range Names {
			t.Run(string(n), func(t *testing.T) {
				got := mustRender(t, n, vars)
				path := filepath.Join("testdata", string(n)+".golden.md")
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
					t.Errorf("%s differs from golden (-want +got):\n%s", n, d)
				}
			})
		}
	})
}

func TestInstructions(t *testing.T) {
	const rules = "Run the ci.yml steps locally before every push."
	t.Run("WI-5_block_after_the_template_in_every_worker_prompt", func(t *testing.T) {
		for _, n := range Names {
			v := vars
			v.Instructions = rules
			out := mustRender(t, n, v)
			base := mustRender(t, n, vars)
			if want := base + "\n" + InstructionsHeading + "\n" + rules + "\n"; out != want {
				t.Errorf("%s: got %q, want the base prompt plus the block", n, out)
			}
		}
	})
	t.Run("WI-5_no_instructions_no_block", func(t *testing.T) {
		if out := mustRender(t, Worker, vars); strings.Contains(out, InstructionsHeading) {
			t.Errorf("block present without instructions:\n%s", out)
		}
	})
	t.Run("WI-5_instructions_are_not_expanded", func(t *testing.T) {
		v := vars
		v.Instructions = "use {{HINT}} and {{INCLUDE:status-line}}"
		if out := mustRender(t, Worker, v); !strings.Contains(out, v.Instructions) {
			t.Errorf("instructions altered:\n%s", out)
		}
	})
}

func TestWorkerPromptsNameBlockedReasons(t *testing.T) {
	for _, n := range Names {
		t.Run("BR-1_"+string(n), func(t *testing.T) {
			out := mustRender(t, n, vars)
			for _, r := range faninmcp.Reasons {
				if !strings.Contains(out, "`"+string(r)+"`") {
					t.Errorf("%s does not name the blocked reason %s", n, r)
				}
			}
		})
	}
}

func TestWorkerPromptsAskForScope(t *testing.T) {
	for _, n := range Names {
		out := mustRender(t, n, vars)
		if !strings.Contains(out, "`fanin_ask`") {
			continue
		}
		t.Run("SC-8_"+string(n), func(t *testing.T) {
			if !strings.Contains(out, scopeAskSentence) {
				t.Errorf("%s does not tell the worker to ask a scope question for a file outside the scope", n)
			}
		})
	}
}

// see SCENARIOS QL-28
func TestPromptLessons(t *testing.T) {
	block := "Lessons from past reviews:\n- do a (rule a, 3 hits, last 2026-12-06)\n"
	t.Run("QL-28_lessons_follow_the_rules_and_precede_the_handover", func(t *testing.T) {
		v := vars
		v.Lessons, v.PRRules, v.Handover = block, "titles: conventional", "## Handover\nnext"
		for _, n := range Names {
			out := mustRender(t, n, v)
			at, rules, ho := strings.Index(out, block), strings.Index(out, "titles: conventional"), strings.Index(out, "## Handover")
			if at < 0 || at < rules || at > ho {
				t.Errorf("%s: lessons at %d, rules at %d, handover at %d; want rules < lessons < handover", n, at, rules, ho)
			}
		}
	})
	t.Run("QL-28_no_lessons_no_block", func(t *testing.T) {
		if out := mustRender(t, Worker, vars); strings.Contains(out, "Lessons from") {
			t.Errorf("prompt without lessons has a lessons block")
		}
	})
}

// see SCENARIOS CH-52
func TestPromptReservedSeries(t *testing.T) {
	series := []string{`adr/(\d{4})-`, `migrations/(\d{4})_`}
	t.Run("CH-52_every_worker_prompt_names_the_series_and_fanin_reserve", func(t *testing.T) {
		v := vars
		v.Series = series
		for _, n := range Names {
			out := mustRender(t, n, v)
			if !strings.Contains(out, SeriesHeading) || !strings.Contains(out, "`fanin_reserve`") {
				t.Errorf("%s: no reserve block:\n%s", n, out)
			}
			for _, s := range series {
				if !strings.Contains(out, "`"+s+"`") {
					t.Errorf("%s does not name the series %s", n, s)
				}
			}
		}
	})
	t.Run("CH-75_the_reserve_block_names_a_wait_on_lower_numbers_a_wait_never_a_question", func(t *testing.T) {
		v := vars
		v.Series = series
		out := mustRender(t, Worker, v)
		if !strings.Contains(out, SeriesWaitInstruction) {
			t.Errorf("prompt lacks the series wait rule:\n%s", out)
		}
	})
	t.Run("CH-52_no_series_no_block", func(t *testing.T) {
		if out := mustRender(t, Worker, vars); strings.Contains(out, SeriesHeading) {
			t.Errorf("prompt without series has a reserve block")
		}
	})
}

// see SCENARIOS SC-36
func TestPromptSharedPathsSC36(t *testing.T) {
	shared := []string{"scripts/scenario-open.txt", "quality/baseline.json"}
	t.Run("SC-36_every_worker_prompt_names_the_shared_paths_and_the_recompute", func(t *testing.T) {
		v := vars
		v.Shared = shared
		for _, n := range Names {
			out := mustRender(t, n, v)
			if !strings.Contains(out, SharedHeading) || !strings.Contains(out, SharedInstruction) {
				t.Errorf("%s: no shared-paths block:\n%s", n, out)
			}
			for _, s := range shared {
				if !strings.Contains(out, "- `"+s+"`") {
					t.Errorf("%s does not name the shared path %s", n, s)
				}
			}
		}
	})
	t.Run("SC-36_no_shared_paths_no_block", func(t *testing.T) {
		if out := mustRender(t, Worker, vars); strings.Contains(out, SharedHeading) {
			t.Errorf("prompt without shared paths has a shared-paths block")
		}
	})
}
