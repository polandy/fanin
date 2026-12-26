package sched

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
)

const (
	movedHead = "def456"
	docsGlob  = "docs/"
)

var errFilesDown = errors.New("files API down")

// policyRig is a PR rig of a project under merge.policy policy with autoPaths, on a forge of kind, whose PR
// changes files.
func policyRig(t *testing.T, policy string, autoPaths []string, kind forge.Kind, files ...string) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.Policy, cfg.Projects[0].Merge.AutoPaths = policy, autoPaths
	r := prRig(t, cfg)
	r.f.files = files
	r.gates = &fakeGates{forge: r.f, kind: kind}
	return r
}

// readyPR starts task a1, reports the PR and waits for its gate verdict.
func (r *mergeRig) readyPR() model.Run {
	r.t.Helper()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.until(r.hasEvent("a1", model.EventGateVerdict))
	return run
}

// verdicts waits until a1 has n gate verdicts and returns them.
func (r *mergeRig) verdicts(n int) []string {
	r.t.Helper()
	r.until(func() bool { return len(r.events("a1", model.EventGateVerdict)) >= n })
	return r.events("a1", model.EventGateVerdict)
}

func movedPR() forge.PR {
	pr := greenPR()
	pr.HeadSHA = movedHead
	return pr
}

func TestMergePolicy(t *testing.T) {
	parallel(t)
	goReady := ReadyDetail + "#42: GREEN " + prTitle + "; " + GoPolicyNote
	merges := []string{merged42, hooked42}

	t.Run("MG-12_policy_auto_merges_a_green_PR_without_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyAuto, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-12_policy_go_leaves_a_green_PR_ready_for_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		if diff := cmp.Diff([]string{goReady}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
	t.Run("MG-12_policy_go_merges_on_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.noMerge()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-12_GT-8_the_ready_line_carries_the_pre_go_check_output", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.cfg.Projects[0].PreGoCheck = preGoCmd
		r.preGo = hook.NewPreGo(&preGoRunner{out: preGoOut})
		r.start()
		r.readyPR()
		if diff := cmp.Diff([]string{goReady + "; " + preGoLine}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.noMerge()
	})
	t.Run("MG-12_auto_paths_that_match_every_file_merge_without_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, []string{docsGlob, "*.md"}, forge.KindGitHub, docFile, "README.md")
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskDone))
		want := GreenDetail + "#42: GREEN " + prTitle + " (" + AutoPathsNote + ")"
		if diff := cmp.Diff([]string{want}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-12_one_file_outside_the_auto_paths_waits_for_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, []string{docsGlob}, forge.KindGitHub, docFile, codeFile)
		r.start()
		r.readyPR()
		if diff := cmp.Diff([]string{goReady}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.noMerge()
	})
	t.Run("MG-12_FP-6_an_unreadable_file_list_asks_the_owner_and_never_merges", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, []string{docsGlob}, forge.KindGitHub)
		r.f.filesErr, r.f.filesOK = errFilesDown, 1 // the gate itself reads them first
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		det := r.events("a1", model.EventTaskState)
		if last := det[len(det)-1]; !strings.Contains(last, FilesUnreadDetail+"#42") ||
			!strings.Contains(last, errFilesDown.Error()) {
			t.Errorf("question = %q, want the unreadable file list", last)
		}
		if v := r.events("a1", model.EventGateVerdict); len(v) != 0 {
			t.Errorf("verdicts = %q, want none", v)
		}
		r.noMerge()
	})
	t.Run("GH-29_a_transient_file_list_error_gates_again_without_a_question", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, []string{docsGlob}, forge.KindGitHub, docFile)
		r.f.filesErr, r.f.filesFail, r.f.filesOK = forge.ErrNetwork, 1, 1 // the gate itself reads them first
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerRetry]; return ok })
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.events("a1", model.EventTaskState); strings.Contains(strings.Join(got, "\n"), FilesUnreadDetail) {
			t.Errorf("task states = %q, want no question after a transient read", got)
		}
	})
	t.Run("MG-12_a_head_that_moved_before_the_merge_needs_a_new_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.f.answer(movedPR())
		r.goMerge("a1")
		if v := r.verdicts(2); v[1] != goReady {
			t.Errorf("verdicts = %q, want a new ready verdict for the moved head", v)
		}
		r.noMerge()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-6_MG-12_the_merge_is_bound_to_the_head_of_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
			t.Errorf("bound heads (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-6_a_head_the_forge_says_moved_waits_for_a_new_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.m.err = fmt.Errorf("%w: head branch was modified", forge.ErrHeadMoved)
		r.start()
		r.readyPR()
		r.goMerge("a1")
		if v := r.verdicts(2); v[1] != goReady {
			t.Errorf("verdicts = %q, want a new ready verdict after the moved head", v)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s", got, model.TaskGating)
		}
	})
	t.Run("MG-12_a_fix_after_a_red_re_gate_needs_a_new_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		run := r.readyPR()
		r.f.answer(redPR())
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskRunning))
		r.f.answer(movedPR())
		r.report(run, donePR)
		if v := r.verdicts(2); v[1] != goReady {
			t.Errorf("verdicts = %q, want a ready verdict for the fixed head", v)
		}
		r.noMerge()
	})
	t.Run("MG-12_SP-18_the_go_survives_a_restart", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.quiet()
		r.restart()
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-12_SP-18_a_go_given_while_fanind_is_down_merges_after_the_start", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.quiet()
		r.stop()
		r.goMerge("a1")
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-12_GT-7_Gitea_docs_only_waits_for_the_go_under_policy_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitea, docFile)
		r.start()
		r.readyPR()
		want := ReadyDetail + "#42: GREEN docs " + prTitle + "; " + GoPolicyNote
		if diff := cmp.Diff([]string{want}, r.verdicts(1)); diff != "" {
			t.Errorf("verdicts (-want +got):\n%s", diff)
		}
		r.noMerge()
	})
	t.Run("MG-12_GT-7_Gitea_auto_paths_merge_without_the_go", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, []string{docsGlob}, forge.KindGitea, docFile)
		r.start()
		r.readyPR()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
}
