package plan_test

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	rhScenario = "docs/dev/scenarios/RH-remote-hosts.md"
	rhSpec     = "docs/dev/spec/remote-hosts.md"
	rhCode     = "internal/hosttunnel/**"
	makeCI     = "make ci"
	rhShort    = "docs/dev/scenarios/RH.md"
	projName   = "fanin"
	baseName   = "main"
	ownerText  = "split the store"
)

// fakeRepo is the base branch as a map of path to content.
type fakeRepo struct{ files map[string]string }

func (f fakeRepo) Files(context.Context, string, string) ([]string, error) {
	out := make([]string, 0, len(f.files))
	for p := range f.files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func (f fakeRepo) Show(_ context.Context, _, _, path string) (string, error) {
	return f.files[path], nil
}

func baseRepo() fakeRepo {
	return fakeRepo{files: map[string]string{
		rhScenario:                            "## Remote hosts\n\n([spec](spec/remote-hosts.md))\n\n**RH-1**\n- Test: `internal/hosttunnel/tunnel_test.go`.\n",
		rhSpec:                                "# Remote hosts\n",
		"docs/dev/scenarios/PL-plan-tasks.md": "## Plan\n\n([spec](spec/plan.md))\n- Test: `internal/plan/plan_test.go`.\n",
		"docs/dev/spec/plan.md":               "# Plan\n",
		"internal/hosttunnel/tunnel.go":       "package hosttunnel\n",
	}}
}

func onePlan(paths []string, creates ...string) plan.Plan {
	return plan.Plan{Mode: plan.ModeReview, Summary: "s", Tasks: []plan.Task{{Key: "a", Title: "a", Prompt: "p",
		AllowedPaths: paths, Creates: creates, Checks: []string{makeCI}}}}
}

func refine(t *testing.T, repo fakeRepo, p plan.Plan) plan.Refined {
	t.Helper()
	got, err := plan.Refine(t.Context(), repo, repoDir, baseName, p)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRefine(t *testing.T) {
	t.Run("PL-8_a_missing_path_with_one_prefix_match_is_repaired_to_that_file", func(t *testing.T) {
		got := refine(t, baseRepo(), onePlan([]string{rhCode, rhShort}))
		want := []string{rhCode, rhScenario, rhSpec}
		if diff := cmp.Diff(want, got.Plan.Tasks[0].AllowedPaths); diff != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", diff)
		}
		wantFix := []plan.Repair{{Task: "a", From: rhShort, To: rhScenario}}
		if diff := cmp.Diff(wantFix, got.Repairs); diff != "" || len(got.Missing) != 0 {
			t.Errorf("repairs (-want +got):\n%s\nmissing = %v, want none", diff, got.Missing)
		}
	})

	t.Run("PL-8_a_missing_path_with_no_match_or_two_matches_is_listed_not_guessed", func(t *testing.T) {
		repo := baseRepo()
		repo.files["docs/dev/scenarios/RH-extra.md"] = "x"
		p := onePlan([]string{rhShort, "docs/dev/scenarios/ZZ.md", "docs/dev/spec/none.md"})
		repo.files["docs/dev/spec/none-a.md"], repo.files["docs/dev/spec/none-b.md"] = "x", "x"
		got := refine(t, repo, p)
		want := []plan.Missing{{Task: "a", Path: rhShort}, {Task: "a", Path: "docs/dev/scenarios/ZZ.md"},
			{Task: "a", Path: "docs/dev/spec/none.md"}}
		if diff := cmp.Diff(want, got.Missing); diff != "" || len(got.Repairs) != 0 {
			t.Errorf("missing (-want +got):\n%s\nrepairs = %v, want none", diff, got.Repairs)
		}
	})

	t.Run("PL-8_a_glob_and_an_existing_file_are_left_alone", func(t *testing.T) {
		paths := []string{"docs/dev/scenarios/ZZ*.md", "internal/nothing/**", "internal/hosttunnel/tunnel.go"}
		got := refine(t, baseRepo(), onePlan(paths))
		if len(got.Missing) != 0 || len(got.Repairs) != 0 {
			t.Errorf("missing %v, repairs %v; want none for a glob and an existing file", got.Missing, got.Repairs)
		}
		if !slices.Contains(got.Plan.Tasks[0].AllowedPaths, "internal/nothing/**") {
			t.Errorf("allowed_paths = %v, want the glob kept", got.Plan.Tasks[0].AllowedPaths)
		}
	})

	t.Run("PL-8_a_path_the_task_declares_as_new_is_accepted", func(t *testing.T) {
		got := refine(t, baseRepo(), onePlan([]string{"internal/hosttunnel/new.go"}, "internal/hosttunnel/new.go"))
		if len(got.Missing) != 0 || len(got.Repairs) != 0 {
			t.Errorf("missing %v, repairs %v; want none for a created path", got.Missing, got.Repairs)
		}
	})

	t.Run("PL-8_code_under_a_spec_area_adds_that_areas_spec_and_scenarios_once", func(t *testing.T) {
		got := refine(t, baseRepo(), onePlan([]string{rhCode, rhSpec}))
		if diff := cmp.Diff([]string{rhCode, rhSpec, rhScenario}, got.Plan.Tasks[0].AllowedPaths); diff != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", diff)
		}
	})

	t.Run("PL-8_a_scope_a_glob_already_covers_gets_no_doc_added", func(t *testing.T) {
		got := refine(t, baseRepo(), onePlan([]string{rhCode, "docs/dev/**"}))
		if diff := cmp.Diff([]string{rhCode, "docs/dev/**"}, got.Plan.Tasks[0].AllowedPaths); diff != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", diff)
		}
	})

	t.Run("PL-8_a_docs_only_task_gets_nothing_added", func(t *testing.T) {
		got := refine(t, baseRepo(), onePlan([]string{rhSpec}))
		if diff := cmp.Diff([]string{rhSpec}, got.Plan.Tasks[0].AllowedPaths); diff != "" {
			t.Errorf("allowed_paths (-want +got):\n%s", diff)
		}
	})

	t.Run("PL-8_an_unreadable_base_is_an_error_not_a_verdict", func(t *testing.T) {
		_, err := plan.Refine(t.Context(), failRepo{}, repoDir, "main", onePlan([]string{rhCode}))
		if !errors.Is(err, errRepo) {
			t.Errorf("err = %v, want %v", err, errRepo)
		}
	})
}

func TestCreatesCheck(t *testing.T) {
	t.Run("PL-8_creates_names_only_entries_of_allowed_paths", func(t *testing.T) {
		err := onePlan([]string{"a.go"}, "b.go").Check()
		if !errors.Is(err, plan.ErrBadPlan) || !strings.Contains(err.Error(), "b.go") {
			t.Errorf("err = %v, want ErrBadPlan naming b.go", err)
		}
	})
}

var errRepo = errors.New("repo down")

type failRepo struct{}

func (failRepo) Files(context.Context, string, string) ([]string, error) { return nil, errRepo }

func (failRepo) Show(context.Context, string, string, string) (string, error) { return "", errRepo }

func planWithPath(path string) string {
	return `{"mode":"review","summary":"s","tasks":[{"key":"a","title":"a","prompt":"p","allowed_paths":["` + path +
		`"],"checks":["make ci"]}]}`
}

func TestPlannerSendsMissingPathsBack(t *testing.T) {
	req := plan.Request{Project: projName, Dir: repoDir, Base: baseName, Model: modelID, Text: ownerText}

	t.Run("PL-8_a_plan_with_a_missing_path_goes_back_to_the_planner_once", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(argv, reply(fenced(planWithPath("docs/dev/nothing.md"))))
		rr.Expect(argv, reply(fenced(planWithPath(rhScenario))))
		got, err := planner(rr).WithRepo(baseRepo()).Plan(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		rr.Done()
		if got.Plan.Tasks[0].AllowedPaths[0] != rhScenario || got.Usage != (headless.Usage{Input: 10, Output: 4}) {
			t.Errorf("result = %+v, want the corrected plan and both runs' usage", got)
		}
		if second := string(rr.Calls()[1].Stdin); !strings.Contains(second, "docs/dev/nothing.md") ||
			!strings.Contains(second, "does not exist") {
			t.Errorf("second prompt lacks the missing path:\n%s", second)
		}
	})

	t.Run("PL-8_a_plan_still_missing_a_path_after_the_second_run_is_a_bad_plan", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(argv, reply(fenced(planWithPath("docs/dev/nothing.md"))))
		rr.Expect(argv, reply(fenced(planWithPath("docs/dev/nothing.md"))))
		_, err := planner(rr).WithRepo(baseRepo()).Plan(context.Background(), req)
		if !errors.Is(err, plan.ErrBadPlan) || !strings.Contains(err.Error(), "docs/dev/nothing.md") {
			t.Errorf("err = %v, want ErrBadPlan naming the path", err)
		}
		rr.Done()
	})
}
