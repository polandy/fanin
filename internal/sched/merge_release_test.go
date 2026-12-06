package sched

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

const releasePRTitle = "chore(release): v1.2.0"

// releaseRig is a policy rig whose PR carries a release title.
func releaseRig(t *testing.T, policy string, autoPaths []string) *mergeRig {
	t.Helper()
	r := policyRig(t, policy, autoPaths, forge.KindGitHub, docFile)
	pr := greenPR()
	pr.Title = releasePRTitle
	r.f.prs = []forge.PR{pr}
	return r
}

func TestIsReleaseTitle(t *testing.T) {
	for _, tc := range []struct {
		title string
		want  bool
	}{
		{"chore(release): v1.2.0", true},
		{"release: v1.2.0", true},
		{"release(core): v1.2.0", true},
		{"feat(release)!: new flow", true},
		{"Release: v1.2.0", true},
		{"feat: add the widget", false},
		{"fix: release the lock", false},
		{"chore(release-notes): tidy", false},
		{"docs: how a release works", false},
		{"", false},
	} {
		t.Run("MG-13_"+tc.title, func(t *testing.T) {
			if got := IsReleaseTitle(tc.title); got != tc.want {
				t.Errorf("IsReleaseTitle(%q) = %t, want %t", tc.title, got, tc.want)
			}
		})
	}
}

// see SCENARIOS MG-13
func TestAutoMergeExceptions(t *testing.T) {
	ready := ReadyDetail + "#42: GREEN " + releasePRTitle + "; " + ReleaseNote
	merges := []string{merged42, hooked42}

	t.Run("MG-13_a_release_PR_waits_for_the_go_under_the_default_policy", func(t *testing.T) {
		r := releaseRig(t, config.MergePolicyAuto, nil)
		r.start()
		r.readyPR()
		if diff := cmp.Diff([]string{ready}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
	t.Run("MG-13_the_go_merges_a_release_PR", func(t *testing.T) {
		r := releaseRig(t, config.MergePolicyAuto, nil)
		r.start()
		r.readyPR()
		r.noMerge()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-13_merge_auto_paths_never_release_a_release_PR", func(t *testing.T) {
		r := releaseRig(t, config.MergePolicyGo, []string{docsGlob})
		r.start()
		r.readyPR()
		if diff := cmp.Diff([]string{ready}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.noMerge()
	})
	t.Run("MG-13_a_plain_green_PR_merges_under_the_default_policy", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-13_a_project_without_a_policy_key_is_auto", func(t *testing.T) {
		r := policyRig(t, "", nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// TestMilestoneReleaseWaitsForTheGo covers SCENARIOS MS-8: a milestone's release task never merges by itself.
func TestMilestoneReleaseWaitsForTheGo(t *testing.T) {
	t.Run("MS-8_a_green_release_task_PR_waits_whatever_its_title", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, docFile)
		r.start()
		task := ownerTask("a1")
		task.Labels = []string{model.LabelMilestoneRelease}
		r.addTask(task)
		r.until(r.runIn(RunID("a1", 1), model.RunWorking))
		r.report(r.run(RunID("a1", 1)), donePR)
		got := r.verdicts(1)
		if len(got) != 1 || !strings.HasSuffix(got[0], ReleaseNote) {
			t.Errorf("verdicts = %q; want one ending in %q", got, ReleaseNote)
		}
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
}
