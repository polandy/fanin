package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

var errDiffRead = errors.New("files: HTTP 502")

// fakeDiffSizes answers the changed lines of every PR with lines or err.
type fakeDiffSizes struct {
	lines int
	err   error
}

func (d fakeDiffSizes) DiffLines(context.Context, config.Project, int) (int, error) {
	offLoop("DiffSizes.DiffLines")
	return d.lines, d.err
}

// mergedAttr is the attr of the one merged event of a1.
func (r *mergeRig) mergedAttr(key string) (string, bool) {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), "a1")
	if err != nil {
		r.t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == model.EventMerged {
			v, ok := ev.Attrs[key]
			return v, ok
		}
	}
	r.t.Fatal("no merged event")
	return "", false
}

// see SCENARIOS SF-43
func TestMergedDiffLines(t *testing.T) {
	cases := []struct {
		name  string
		sizes DiffSizes
		want  string
		set   bool
	}{
		{"SF-43_the_merged_event_carries_the_changed_lines", fakeDiffSizes{lines: 42}, "42", true},
		{"SF-43_an_unreadable_diff_still_merges_without_the_attr", fakeDiffSizes{err: errDiffRead}, "", false},
		{"SF-43_no_diff_source_merges_without_the_attr", nil, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := prRig(t, mergeConfig())
			r.diffSizes = c.sizes
			r.start()
			r.report(r.startPR("a1", ""), donePR)
			r.until(r.taskIn("a1", model.TaskDone))
			got, ok := r.mergedAttr(model.AttrDiffLines)
			if ok != c.set || got != c.want {
				t.Errorf("diff_lines = %q (set %v), want %q (set %v)", got, ok, c.want, c.set)
			}
		})
	}
}
