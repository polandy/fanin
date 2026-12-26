package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// treeFiles is a worktree that tracks the files in tracked; every other path is untracked unless it is the red test.
type treeFiles struct {
	fakeBranchWork
	tracked []string
	err     error
}

func (f *treeFiles) Tracked(_ context.Context, _, path string) (bool, error) {
	if path == suspectPath {
		return true, nil
	}
	return slices.Contains(f.tracked, path), f.err
}

// gapRig runs a1, which holds 0106, on a base that holds 0104 and 0105, with a worktree tracking tracked.
func gapRig(t *testing.T, tree *treeFiles) (*mergeRig, *fakeClashes, model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].ReserveNumbers = true
	fc := newFakeClashes(mig0104, mig0105)
	r := prRig(t, cfg)
	r.clashes = fc
	r.branches = tree
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ReserveNumber(ctx, projAlpha, migSeries, "a1", 105)
		return err
	})
	return r, fc, run
}

// suspects fails unless a1 has want suspect_test events.
func (r *mergeRig) suspects(want int) {
	r.t.Helper()
	if got := r.events("a1", model.EventSuspectTest); len(got) != want {
		r.t.Errorf("suspect_test events = %q, want %d", got, want)
	}
}

func TestReserveGapRed(t *testing.T) {
	parallel(t)
	t.Run("CH-117_a_red_on_a_branch_without_the_merged_lower_number_merges_the_base_and_names_no_suspect", func(t *testing.T) {
		r, _, run := gapRig(t, &treeFiles{tracked: []string{mig0104}})
		r.report(run, verifyRed("12"))
		got := r.nudgedWith(run, 1)
		want, err := prompt.Render(prompt.NudgeReserveGap, prompt.Vars{Repo: pathAlpha, Base: baseMain,
			Hint: "0105"})
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("nudge (-want +got):\n%s", diff)
		}
		r.until(r.runIn(run.ID, model.RunWorking))
		r.suspects(0)
		r.noQuestions("a1")
	})
	t.Run("CH-117_a_second_red_with_the_gap_still_there_pauses_and_names_no_suspect", func(t *testing.T) {
		r, _, run := gapRig(t, &treeFiles{tracked: []string{mig0104}})
		r.report(run, verifyRed("12"))
		r.nudgedWith(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.report(run, verifyRed("40"))
		r.until(r.taskIn("a1", model.TaskPaused))
		r.suspects(0)
		if got := r.events("a1", model.EventTaskState); !slices.ContainsFunc(got, func(d string) bool { return strings.Contains(d, ReserveGapDetail+"0105") }) {
			t.Errorf("task_state = %q, want one naming the missing number", got)
		}
	})
	t.Run("CH-117_a_branch_with_the_number_below_names_the_suspect", func(t *testing.T) {
		r, _, run := gapRig(t, &treeFiles{tracked: []string{mig0104, mig0105}})
		r.report(run, verifyRed("12"))
		r.nudgedWith(run, 1)
		r.suspects(1)
	})
	t.Run("CH-117_an_unreadable_base_leaves_the_report_to_the_suspect_rules", func(t *testing.T) {
		r, fc, run := gapRig(t, &treeFiles{tracked: []string{mig0104}})
		fc.mu.Lock()
		fc.baseFail = errors.New("fetch failed")
		fc.mu.Unlock()
		r.report(run, verifyRed("12"))
		r.nudgedWith(run, 1)
		r.suspects(1)
	})
	t.Run("CH-117_an_unreadable_worktree_leaves_the_report_to_the_suspect_rules", func(t *testing.T) {
		r, _, run := gapRig(t, &treeFiles{err: errors.New("git ls-files failed")})
		r.report(run, verifyRed("12"))
		r.nudgedWith(run, 1)
		r.suspects(1)
	})
}
