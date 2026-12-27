package plan_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	repoDir = "/work/repo"
	modelID = "opus"
)

const optionsJSON = `{"mode":"options","summary":"two ways","recommended":1,
 "approaches":[{"name":"one table","summary":"s","risks":["r"],"non_goals":["n"]},
  {"name":"two tables","summary":"s","risks":[],"non_goals":[]}],
 "tasks":[{"key":"schema","title":"the schema","prompt":"write it","allowed_paths":["internal/plan/**"],"checks":["make ci"]},
  {"key":"sched","title":"sched","prompt":"wire it","allowed_paths":[],"checks":["go test"],"after":["schema"],"model":"opus"}]}`

const reviewJSON = `{"mode":"review","summary":"the owner's plan","risks":["slow"],"gaps":["no rollback"],
 "tasks":[{"key":"a","title":"a","prompt":"do a","allowed_paths":["docs/**"],"checks":["make ci"]}]}`

func fenced(js string) string { return "I read the repo.\n```json\n" + js + "\n```\n" }

func TestParse(t *testing.T) {
	t.Run("PL-2_an_options_plan_parses_from_the_last_json_block", func(t *testing.T) {
		got, err := plan.Parse("```json\n{}\n```\n" + fenced(optionsJSON))
		if err != nil {
			t.Fatal(err)
		}
		want := plan.Plan{Mode: plan.ModeOptions, Summary: "two ways", Recommended: 1,
			Approaches: []plan.Approach{{Name: "one table", Summary: "s", Risks: []string{"r"}, NonGoals: []string{"n"}},
				{Name: "two tables", Summary: "s", Risks: []string{}, NonGoals: []string{}}},
			Tasks: []plan.Task{
				{Key: "schema", Title: "the schema", Prompt: "write it", AllowedPaths: []string{"internal/plan/**"},
					Checks: []string{"make ci"}},
				{Key: "sched", Title: "sched", Prompt: "wire it", Model: "opus", AllowedPaths: []string{},
					Checks: []string{"go test"}, After: []string{"schema"}},
			}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("plan (-want +got):\n%s", diff)
		}
		raw, err := got.Encode()
		if err != nil {
			t.Fatal(err)
		}
		back, err := plan.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(got, back); diff != "" {
			t.Errorf("Decode(Encode) (-want +got):\n%s", diff)
		}
	})

	t.Run("PL-2_a_review_plan_has_risks_and_gaps_and_no_approaches", func(t *testing.T) {
		got, err := plan.Parse(fenced(reviewJSON))
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != plan.ModeReview || len(got.Approaches) != 0 || len(got.Gaps) != 1 || len(got.Tasks) != 1 {
			t.Errorf("plan = %+v, want a review with one gap and one task", got)
		}
	})

	bad := map[string]string{
		"no_fence":          optionsJSON,
		"junk_in_the_fence": fenced("not json"),
		"unknown_key":       fenced(strings.Replace(reviewJSON, `"mode"`, `"extra":1,"mode"`, 1)),
		"no_tasks":          fenced(`{"mode":"review","summary":"s","tasks":[]}`),
		"bad_key":           fenced(strings.Replace(reviewJSON, `"key":"a"`, `"key":"A b"`, 1)),
		"no_checks":         fenced(strings.Replace(reviewJSON, `"checks":["make ci"]`, `"checks":[]`, 1)),
		"one_approach": fenced(strings.Replace(optionsJSON, `},
  {"name":"two tables","summary":"s","risks":[],"non_goals":[]}`, `}`, 1)),
		"recommended_beyond": fenced(strings.Replace(optionsJSON, `"recommended":1`, `"recommended":2`, 1)),
		"review_approaches":  fenced(strings.Replace(optionsJSON, `"mode":"options"`, `"mode":"review"`, 1)),
		"duplicate_key":      fenced(strings.Replace(optionsJSON, `"key":"sched"`, `"key":"schema"`, 1)),
		"after_a_later_task": fenced(strings.Replace(optionsJSON, `"after":["schema"]`, `"after":["sched"]`, 1)),
		"absolute_path":      fenced(strings.Replace(reviewJSON, `"docs/**"`, `"/etc"`, 1)),
		"escaping_path":      fenced(strings.Replace(reviewJSON, `"docs/**"`, `"../x"`, 1)),
	}
	for name, out := range bad {
		t.Run("PL-2_bad_plan_"+name+"_is_ErrBadPlan", func(t *testing.T) {
			got, err := plan.Parse(out)
			if !errors.Is(err, plan.ErrBadPlan) {
				t.Errorf("Parse = %+v, %v; want ErrBadPlan", got, err)
			}
			if name == "one_approach" && !strings.Contains(fmt.Sprint(err), "1 approaches") {
				t.Errorf("Parse err = %v, want the approach count", err)
			}
		})
	}
}

func TestTaskPrompt(t *testing.T) {
	t.Run("PL-4_the_queued_prompt_carries_the_checks", func(t *testing.T) {
		got := plan.Task{Prompt: "do it\n", Checks: []string{"make ci", " a test "}}.TaskPrompt()
		want := "do it\n\nChecks (make each pass; the review verifies them):\n- make ci\n- a test\n"
		if got != want {
			t.Errorf("TaskPrompt = %q, want %q", got, want)
		}
	})
}

func reply(out string) testutil.Reply {
	return testutil.Reply{Stdout: fmt.Sprintf(`{"is_error":false,"result":%q,"usage":{"input_tokens":5,"output_tokens":2}}`, out)}
}

func planner(r runtime.Runner) *plan.Planner {
	return plan.New(headless.New(runtime.Timed(r, clock.NewManual(time.Unix(0, 0)), slog.New(slog.DiscardHandler))), 0)
}

var argv = []string{"claude", "-p", "--output-format", "json", "--model", modelID, "--allowedTools", "Read,Glob,Grep"}

func TestPlanner(t *testing.T) {
	req := plan.Request{Project: "fanin", Dir: repoDir, Base: "main", Model: modelID, Text: "split the store"}

	t.Run("PL-3_the_plan_run_is_read_only_in_the_repo", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(argv, reply(fenced(reviewJSON)))
		got, err := planner(rr).Plan(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		rr.Done()
		if got.Plan.Mode != plan.ModeReview || got.Usage != (headless.Usage{Input: 5, Output: 2}) {
			t.Errorf("result = %+v, want the review plan and its usage", got)
		}
		c := rr.Calls()[0]
		if c.Dir != repoDir {
			t.Errorf("dir = %q, want %q", c.Dir, repoDir)
		}
		for _, s := range []string{"split the store", "read-only", `"allowed_paths"`, string(plan.ModeReview)} {
			if !strings.Contains(string(c.Stdin), s) {
				t.Errorf("prompt lacks %q:\n%s", s, c.Stdin)
			}
		}
	})

	t.Run("PL-5_the_prompt_asks_for_tasks_under_the_soft_size_cap", func(t *testing.T) {
		p := plan.Prompt(req)
		for _, s := range []string{"at most about 400 changed lines", "at most about 15 files", "soft", "one finding cluster per PR"} {
			if !strings.Contains(p, s) {
				t.Errorf("prompt lacks %q:\n%s", s, p)
			}
		}
	})

	t.Run("PL-4_a_revision_prompt_carries_the_previous_plan_and_the_feedback", func(t *testing.T) {
		rev := req
		rev.Previous, rev.Feedback = `{"mode":"review"}`, "fewer tasks"
		p := plan.Prompt(rev)
		for _, s := range []string{rev.Previous, "fewer tasks", "did not approve"} {
			if !strings.Contains(p, s) {
				t.Errorf("prompt lacks %q:\n%s", s, p)
			}
		}
	})

	t.Run("OA-45_prompt_decides_routine_choices_and_names_the_owner_only_classes", func(t *testing.T) {
		p := plan.Prompt(req)
		for _, s := range []string{"Never leave an open question to the owner about a routine choice", faninmcp.NonRoutineText()} {
			if !strings.Contains(p, s) {
				t.Errorf("prompt lacks %q:\n%s", s, p)
			}
		}
	})

	t.Run("PL-2_junk_output_is_ErrBadPlan_with_the_usage", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(argv, reply("I could not decide."))
		got, err := planner(rr).Plan(context.Background(), req)
		if !errors.Is(err, plan.ErrBadPlan) || got.Usage.Total() != 7 {
			t.Errorf("Plan = %+v, %v; want ErrBadPlan with the run's usage", got, err)
		}
	})

	t.Run("PL-2_a_failed_run_is_ErrBadPlan", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: "boom"})
		if _, err := planner(rr).Plan(context.Background(), req); !errors.Is(err, plan.ErrBadPlan) {
			t.Errorf("Plan err = %v, want ErrBadPlan", err)
		}
	})

	t.Run("PL-2_a_request_without_a_model_is_refused_before_a_run", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		bad := req
		bad.Model = ""
		if _, err := planner(rr).Plan(context.Background(), bad); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Plan err = %v, want ErrInvalidSpec", err)
		}
		if n := len(rr.Calls()); n != 0 {
			t.Errorf("%d runs, want none", n)
		}
	})
}

func TestQuestion(t *testing.T) {
	t.Run("PL-3_the_question_stands_on_its_own", func(t *testing.T) {
		p, err := plan.Parse(fenced(optionsJSON))
		if err != nil {
			t.Fatal(err)
		}
		q := plan.Question("fanin", "p1", 2, p)
		for _, s := range []string{"Plan revision 2 of task p1 (project fanin)", "Approach 2: two tables (recommended",
			"Non-goals:\n- n", "- sched: sched (after schema)", "paths: internal/plan/**", "paths: any", "checks: make ci",
			"Approve to queue"} {
			if !strings.Contains(q, s) {
				t.Errorf("question lacks %q:\n%s", s, q)
			}
		}
	})
}

func TestExternalAfter(t *testing.T) {
	ext := strings.Replace(optionsJSON, `"after":["schema"]`, `"after":["schema","t3"]`, 1)
	t.Run("PL-7_an_after_that_is_no_plan_key_is_an_external_task_id", func(t *testing.T) {
		p, err := plan.Parse(fenced(ext))
		if err != nil {
			t.Fatalf("Parse: %v, want a plan: an existing task ID is allowed in after", err)
		}
		if diff := cmp.Diff([]string{"t3"}, p.External(p.Tasks[1])); diff != "" {
			t.Errorf("External (-want +got):\n%s", diff)
		}
		if got := p.External(p.Tasks[0]); len(got) != 0 {
			t.Errorf("External of the first task = %v, want none", got)
		}
	})
	t.Run("PL-7_a_later_or_own_key_in_after_stays_ErrBadPlan", func(t *testing.T) {
		own := strings.Replace(optionsJSON, `"after":["schema"]`, `"after":["sched"]`, 1)
		if _, err := plan.Parse(fenced(own)); !errors.Is(err, plan.ErrBadPlan) {
			t.Errorf("Parse = %v, want ErrBadPlan", err)
		}
	})
	t.Run("PL-7_the_question_lists_the_external_edges_per_task", func(t *testing.T) {
		p, err := plan.Parse(fenced(ext))
		if err != nil {
			t.Fatal(err)
		}
		q := plan.Question("fanin", "p1", 1, p)
		if want := "waits on existing tasks: t3"; !strings.Contains(q, want) {
			t.Errorf("question lacks %q:\n%s", want, q)
		}
	})
	t.Run("PL-7_the_prompt_allows_open_task_ids_in_after", func(t *testing.T) {
		got := plan.Prompt(plan.Request{Project: "fanin", Base: "main", Text: "goal"})
		if want := "ID of an open task of project fanin"; !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q", want)
		}
	})
}

// see SCENARIOS MC-18
func TestPlannerRunsAgainstTheEndpoint(t *testing.T) {
	ep := &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/claude-local"}
	want := slices.Clone(argv)
	want[slices.Index(want, modelID)] = ep.Model
	want = slices.Insert(want, slices.Index(want, "--allowedTools"), "--permission-mode", "default")
	rr := testutil.NewRecordingRunner(t)
	rr.Expect(ep.Wrap(want), reply(fenced(reviewJSON)))
	req := plan.Request{Project: "fanin", Dir: repoDir, Base: "main", Model: modelID, Text: "split the store", Endpoint: ep}
	if _, err := planner(rr).Plan(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	rr.Done()
}

// see SCENARIOS MC-23
func TestPlannerRefusesARepositorySandbox(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		starts         int
	}{
		{"MC-23_a_repository_with_a_sandbox_is_refused", `{"sandbox":{"enabled":true}}`, 0},
		{"MC-23_a_repository_without_one_starts", `{"model":"opus"}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(tc.settings), 0o600); err != nil {
				t.Fatal(err)
			}
			rr := testutil.NewRecordingRunner(t)
			ep := &runtime.Endpoint{BaseURL: "http://127.0.0.1:8080", Model: "qwen", ConfigDir: "/srv/claude-local"}
			if tc.starts > 0 {
				want := slices.Clone(argv)
				want[slices.Index(want, modelID)] = ep.Model
				want = slices.Insert(want, slices.Index(want, "--allowedTools"), "--permission-mode", "default")
				rr.Expect(ep.Wrap(want), reply(fenced(reviewJSON)))
			}
			_, err := planner(rr).Plan(t.Context(), plan.Request{Project: "fanin", Dir: dir, Base: "main", Model: modelID,
				Text: "split the store", Endpoint: ep})
			if refused := errors.Is(err, runtime.ErrRepoRules); refused != (tc.starts == 0) || len(rr.Calls()) != tc.starts {
				t.Errorf("Plan = %v with %d starts, want %d", err, len(rr.Calls()), tc.starts)
			}
		})
	}
}
