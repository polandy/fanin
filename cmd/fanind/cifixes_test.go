package main

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

func TestTouchesJob(t *testing.T) {
	red := []string{"ci / build", "lint"}
	for _, tc := range []struct {
		name, file string
		want       bool
	}{
		{"MG-8_a_workflow_file_touches_every_job", ".github/workflows/ci.yml", true},
		{"MG-8_a_gitea_workflow_file", ".gitea/workflows/test.yaml", true},
		{"MG-8_a_file_named_like_the_failing_check", "scripts/build.sh", true},
		{"MG-8_an_unrelated_file", "internal/sched/sched.go", false},
		{"MG-8_a_file_without_a_name", ".", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := touchesJob(tc.file, red); got != tc.want {
				t.Errorf("touchesJob(%q) = %v, want %v", tc.file, got, tc.want)
			}
		})
	}
}

// prForge answers one PR view and its files.
type prForge struct {
	forge.Forge
	view  forge.PR
	files []string
}

func (f *prForge) PR(context.Context, string, int) (forge.PR, error) { return f.view, nil }

func (f *prForge) Files(context.Context, string, int) ([]string, error) { return f.files, nil }

func TestFixesRedChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		states []forge.CheckState
		want   bool
	}{
		{"MG-8_green_checks_pass", []forge.CheckState{forge.CheckSuccess, forge.CheckSkipped}, true},
		{"MG-8_a_pending_check_still_gates", []forge.CheckState{forge.CheckSuccess, forge.CheckPending}, true},
		{"MG-8_a_failed_check_fails_closed", []forge.CheckState{forge.CheckSuccess, forge.CheckFailure}, false},
		{"MG-8_a_cancelled_check_fails_closed", []forge.CheckState{forge.CheckSuccess, forge.CheckCancelled}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := forge.PR{State: forge.StateOpen}
			for _, s := range tc.states {
				view.Checks = append(view.Checks, forge.Check{Name: "ci", State: s})
			}
			fs, p := assetRig(t, &prForge{view: view, files: []string{".github/workflows/ci.yml"}}, 1)
			got, err := fs.FixesRed(context.Background(), p, 7, []string{"ci"})
			if err != nil || got != tc.want {
				t.Errorf("FixesRed = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}
