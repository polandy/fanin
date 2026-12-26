package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/sched"
)

const (
	ciYML      = ".github/workflows/ci.yml"
	releaseYML = ".github/workflows/release-please.yml"

	checkLint    = "lint"
	checkRelease = "release-please"
	checkStatus  = "ci/legacy"
)

// see SCENARIOS MG-8
func TestTouchesJob(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change forge.FileChange
		job    sched.RedJob
		want   bool
	}{
		{"MG-8_the_workflow_file_of_the_failing_job", forge.FileChange{Path: ciYML},
			sched.RedJob{Check: checkLint, Workflow: ciYML}, true},
		{"MG-8_another_workflow_file", forge.FileChange{Path: ciYML},
			sched.RedJob{Check: checkRelease, Workflow: releaseYML}, false},
		{"MG-8_a_workflow_file_when_the_workflow_is_unknown", forge.FileChange{Path: ciYML},
			sched.RedJob{Check: checkLint}, false},
		{"MG-8_a_workflow_file_named_like_the_check_when_the_workflow_is_unknown",
			forge.FileChange{Path: releaseYML}, sched.RedJob{Check: checkRelease}, false},
		{"MG-8_a_gitea_workflow_file_when_the_workflow_is_unknown", forge.FileChange{Path: ".gitea/workflows/golangci.yaml"},
			sched.RedJob{Check: "golangci"}, false},
		{"MG-8_the_failing_workflow_renamed_by_the_PR", forge.FileChange{Path: ".github/workflows/checks.yml", From: ciYML},
			sched.RedJob{Check: checkLint, Workflow: ciYML}, true},
		{"MG-8_another_workflow_renamed_by_the_PR", forge.FileChange{Path: ".github/workflows/checks.yml", From: ciYML},
			sched.RedJob{Check: checkRelease, Workflow: releaseYML}, false},
		{"MG-8_a_file_named_like_the_failing_check", forge.FileChange{Path: "scripts/Playwright.sh"},
			sched.RedJob{Check: "e2e / playwright (1/4)"}, true},
		{"MG-8_a_name_inside_another_word", forge.FileChange{Path: "internal/port/cover.go"},
			sched.RedJob{Check: "recovery"}, false},
		{"MG-8_a_name_whose_first_sighting_is_inside_a_word", forge.FileChange{Path: "scripts/smoke.sh"},
			sched.RedJob{Check: "nosmoke / smoke"}, true},
		{"MG-8_an_unrelated_file", forge.FileChange{Path: "internal/sched/sched.go"}, sched.RedJob{Check: "golangci"}, false},
		{"MG-8_a_file_without_a_name", forge.FileChange{Path: "."}, sched.RedJob{Check: "a.b"}, false},
		{"MG-8_a_short_name", forge.FileChange{Path: "scripts/e2e.sh"}, sched.RedJob{Check: "e2e"}, false},
		{"MG-8_the_generic_name_ci", forge.FileChange{Path: "scripts/ci.sh"}, sched.RedJob{Check: "ci / x"}, false},
		{"MG-8_the_generic_name_test", forge.FileChange{Path: "a/test.go"}, sched.RedJob{Check: "x / test"}, false},
		{"MG-8_the_generic_name_build", forge.FileChange{Path: "scripts/build.sh"}, sched.RedJob{Check: "ci / build"}, false},
		{"MG-8_the_generic_name_main", forge.FileChange{Path: "cmd/x/main.go"}, sched.RedJob{Check: "x / main"}, false},
		{"MG-8_the_generic_name_index", forge.FileChange{Path: "ui/Index.ts"}, sched.RedJob{Check: "index"}, false},
		{"MG-8_the_generic_name_release", forge.FileChange{Path: "docs/release.md"}, sched.RedJob{Check: checkRelease}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := touchesJob(tc.change, tc.job); got != tc.want {
				t.Errorf("touchesJob(%+v, %+v) = %v, want %v", tc.change, tc.job, got, tc.want)
			}
		})
	}
}

// prForge answers one PR view, its files and the workflow path of each run.
type prForge struct {
	forge.Forge
	view     forge.PR
	viewErr  error
	files    []string
	filesErr error
	changes  []forge.FileChange
	// changesErr fails CompleteFiles.
	changesErr error
	paths      map[int64]string
	reads      int
}

var errPath = errors.New("no such run")

func (f *prForge) PR(context.Context, string, int) (forge.PR, error) { return f.view, f.viewErr }

func (f *prForge) Files(context.Context, string, int) ([]string, error) { return f.files, f.filesErr }

func (f *prForge) CompleteFiles(context.Context, string, int) ([]forge.FileChange, error) {
	return f.changes, f.changesErr
}

func (f *prForge) RunWorkflow(_ context.Context, _ string, run int64) (string, error) {
	f.reads++
	if p, ok := f.paths[run]; ok {
		return p, nil
	}
	return "", errPath
}

// plainForge is a forge that reads neither renames nor workflow paths.
type plainForge struct {
	forge.Forge
	pr *prForge
}

func (f plainForge) PR(ctx context.Context, repo string, n int) (forge.PR, error) {
	return f.pr.PR(ctx, repo, n)
}

func (f plainForge) Files(ctx context.Context, repo string, n int) ([]string, error) {
	return f.pr.Files(ctx, repo, n)
}

// openPR is an open PR whose checks have states.
func openPR(states ...forge.CheckState) forge.PR {
	view := forge.PR{State: forge.StateOpen}
	for _, s := range states {
		view.Checks = append(view.Checks, forge.Check{Name: "ci", State: s})
	}
	return view
}

func TestFixesRedChecks(t *testing.T) {
	for _, tc := range []struct {
		name         string
		states       []forge.CheckState
		fixes, broke bool
	}{
		{"MG-8_green_checks_pass", []forge.CheckState{forge.CheckSuccess, forge.CheckSkipped}, true, false},
		{"MG-8_a_pending_check_still_gates", []forge.CheckState{forge.CheckSuccess, forge.CheckPending}, true, false},
		{"MG-8_a_failed_check_fails_closed", []forge.CheckState{forge.CheckSuccess, forge.CheckFailure}, false, true},
		{"MG-8_a_cancelled_check_fails_closed_and_is_not_red", []forge.CheckState{forge.CheckSuccess, forge.CheckCancelled}, false, false},
		{"MG-8_no_check_yet_is_no_fix_and_is_not_red", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, p := assetRig(t, &prForge{view: openPR(tc.states...), changes: []forge.FileChange{{Path: ciYML}}}, 2)
			got, err := fs.FixesRed(context.Background(), p, 7, []sched.RedJob{{Check: checkLint, Workflow: ciYML}})
			if err != nil || got != tc.fixes {
				t.Errorf("FixesRed = %v, %v, want %v", got, err, tc.fixes)
			}
			if got, err = fs.Broken(context.Background(), p, 7); err != nil || got != tc.broke {
				t.Errorf("Broken = %v, %v, want %v", got, err, tc.broke)
			}
		})
	}
}

func TestFixesRedFiles(t *testing.T) {
	ctx := context.Background()
	lint := sched.RedJob{Check: checkLint, Workflow: ciYML}
	release := sched.RedJob{Check: checkRelease, Workflow: releaseYML}
	for _, tc := range []struct {
		name string
		f    prForge
		red  []sched.RedJob
		want bool
		err  error
	}{
		{name: "MG-8_a_PR_that_changes_one_of_two_red_workflows_fixes_not_both",
			f: prForge{changes: []forge.FileChange{{Path: ciYML}}}, red: []sched.RedJob{lint, release}},
		{name: "MG-8_a_PR_that_changes_both_red_workflows",
			f: prForge{changes: []forge.FileChange{{Path: ciYML}, {Path: releaseYML}}}, red: []sched.RedJob{lint, release}, want: true},
		{name: "MG-8_no_red_job_is_fixed_by_nothing", f: prForge{changes: []forge.FileChange{{Path: ciYML}}}},
		{name: "MG-8_a_list_too_long_to_be_complete_falls_back_to_the_paths",
			f: prForge{changesErr: forge.ErrUnreadable, files: []string{ciYML}}, red: []sched.RedJob{lint}, want: true},
		{name: "MG-8_an_unreadable_file_list_is_an_error",
			f: prForge{changesErr: forge.ErrUnreadable, filesErr: forge.ErrNetwork}, red: []sched.RedJob{lint}, err: forge.ErrNetwork},
		{name: "MG-8_a_file_list_the_network_kept_is_an_error",
			f: prForge{changesErr: forge.ErrNetwork, files: []string{ciYML}}, red: []sched.RedJob{lint}, err: forge.ErrNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.f.view = openPR(forge.CheckSuccess)
			fs, p := assetRig(t, &tc.f, 1)
			got, err := fs.FixesRed(ctx, p, 7, tc.red)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("FixesRed = %v, %v, want %v, %v", got, err, tc.want, tc.err)
			}
		})
	}
	t.Run("MG-8_a_forge_without_renames_lists_the_paths", func(t *testing.T) {
		fs, p := assetRig(t, plainForge{pr: &prForge{view: openPR(forge.CheckSuccess), files: []string{ciYML}}}, 1)
		if got, err := fs.FixesRed(ctx, p, 7, []sched.RedJob{lint}); !got || err != nil {
			t.Errorf("FixesRed = %v, %v, want true", got, err)
		}
	})
}

func TestBrokenPR(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		f    prForge
		want bool
		err  error
	}{
		{name: "MG-8_a_PR_closed_unmerged_is_broken", f: prForge{view: forge.PR{State: forge.StateClosed}}, want: true},
		{name: "MG-8_a_merged_PR_is_not_broken", f: prForge{view: forge.PR{State: forge.StateMerged}}},
		{name: "MG-8_an_unreadable_PR_is_an_error", f: prForge{viewErr: forge.ErrNetwork}, err: forge.ErrNetwork},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, p := assetRig(t, &tc.f, 1)
			if got, err := fs.Broken(ctx, p, 7); got != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("Broken = %v, %v, want %v, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestRedJobs(t *testing.T) {
	ctx := context.Background()
	red := []forge.Check{{Name: checkLint, RunID: 1}, {Name: checkVet, RunID: 1}, {Name: checkRelease, RunID: 2},
		{Name: checkStatus}}
	t.Run("MG-8_each_failing_check_gets_the_workflow_of_its_run_read_once", func(t *testing.T) {
		f := &prForge{paths: map[int64]string{1: ciYML, 2: releaseYML}}
		fs, p := assetRig(t, f, 1)
		got, err := fs.RedJobs(ctx, p, red)
		want := []sched.RedJob{{Check: checkLint, Workflow: ciYML}, {Check: checkVet, Workflow: ciYML},
			{Check: checkRelease, Workflow: releaseYML}, {Check: checkStatus}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("RedJobs err %v (-want +got):\n%s", err, diff)
		}
		if f.reads != 2 {
			t.Errorf("run reads = %d, want one per run", f.reads)
		}
	})
	t.Run("MG-8_an_unreadable_path_leaves_the_workflow_unknown_and_is_an_error", func(t *testing.T) {
		fs, p := assetRig(t, &prForge{paths: map[int64]string{1: ciYML}}, 1)
		got, err := fs.RedJobs(ctx, p, red)
		want := []sched.RedJob{{Check: checkLint, Workflow: ciYML}, {Check: checkVet, Workflow: ciYML},
			{Check: checkRelease}, {Check: checkStatus}}
		if diff := cmp.Diff(want, got); !errors.Is(err, errPath) || diff != "" {
			t.Errorf("RedJobs err %v, want %v (-want +got):\n%s", err, errPath, diff)
		}
	})
	t.Run("MG-8_a_forge_without_run_paths_knows_no_workflow", func(t *testing.T) {
		fs, p := assetRig(t, plainForge{pr: &prForge{}}, 0)
		got, err := fs.RedJobs(ctx, p, red[:1])
		if diff := cmp.Diff([]sched.RedJob{{Check: checkLint}}, got); err != nil || diff != "" {
			t.Errorf("RedJobs err %v (-want +got):\n%s", err, diff)
		}
	})
}

func TestCIFixesOfAnUnknownProject(t *testing.T) {
	ctx := context.Background()
	fs, _ := assetRig(t, &prForge{}, 0)
	p := config.Project{Name: "nobody"}
	t.Run("MG-8_red_jobs_keep_their_names_beside_the_error", func(t *testing.T) {
		got, err := fs.RedJobs(ctx, p, []forge.Check{{Name: checkLint, RunID: 1}})
		if diff := cmp.Diff([]sched.RedJob{{Check: checkLint}}, got); err == nil || diff != "" {
			t.Errorf("RedJobs err %v, want an error (-want +got):\n%s", err, diff)
		}
	})
	t.Run("MG-8_no_verdict_on_a_PR", func(t *testing.T) {
		if got, err := fs.Broken(ctx, p, 7); got || err == nil {
			t.Errorf("Broken = %v, %v, want an error", got, err)
		}
		if got, err := fs.FixesRed(ctx, p, 7, []sched.RedJob{{Check: checkLint}}); got || err == nil {
			t.Errorf("FixesRed = %v, %v, want an error", got, err)
		}
	})
}
