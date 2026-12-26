package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

var errDiffRead = errors.New("diff unreadable")

// fakeDiffViews is a PRViews that also reads the diff size.
type fakeDiffViews struct {
	fakePRViews
	lines int64
	err   error
}

func (f *fakeDiffViews) PRDiffLines(context.Context, config.Project, int) (int64, error) {
	offLoop("PRDiffSizes.PRDiffLines")
	return f.lines, f.err
}

// TestMergedDiffLinesSF50: see SCENARIOS SF-50. The merged event carries the lines the PR changed; a forge that
// cannot say, or fails, leaves the attr out and the merge stands.
func TestMergedDiffLinesSF50(t *testing.T) {
	parallel(t)
	merge := func(t *testing.T, prs PRViews) map[string]string {
		t.Helper()
		r := newMergeRig(t, mergeConfig())
		r.prs = prs
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		got := r.attrs("a1", model.EventMerged)
		if len(got) != 1 {
			t.Fatalf("merged events = %d, want 1", len(got))
		}
		return got[0]
	}
	t.Run("SF-50_the_merged_event_records_the_changed_lines", func(t *testing.T) {
		if got := merge(t, &fakeDiffViews{lines: 77})[model.AttrDiffLines]; got != "77" {
			t.Errorf("diff_lines = %q, want 77", got)
		}
	})
	t.Run("SF-50_an_unreadable_diff_records_none_and_the_merge_stands", func(t *testing.T) {
		if got, ok := merge(t, &fakeDiffViews{err: errDiffRead})[model.AttrDiffLines]; ok {
			t.Errorf("diff_lines = %q, want none", got)
		}
	})
	t.Run("SF-50_a_forge_without_diff_sizes_records_none", func(t *testing.T) {
		if got, ok := merge(t, &fakePRViews{pr: forge.PR{}})[model.AttrDiffLines]; ok {
			t.Errorf("diff_lines = %q, want none", got)
		}
	})
}
