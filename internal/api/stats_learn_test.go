package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// learnHead is the merged head of the learn fixture.
const learnHead = "c0ffee1"

// fakeLearn answers fixed learn rows and records the project asked for.
type fakeLearn struct {
	rows    []model.LearnRow
	err     error
	project string
}

func (f *fakeLearn) LearnRows(_ context.Context, project string, _ time.Time) ([]model.LearnRow, error) {
	f.project = project
	return f.rows, f.err
}

func learnEnv(t *testing.T, f *fakeLearn) *env {
	return newEnvConfig(t, func(c *Config) {
		if f != nil {
			c.Learn = f
		}
	})
}

// TestStatsLearnLR9: see SCENARIOS LR-9. The route lists the learn tasks with before and after counts, passes the
// project on and fails on an unreadable store instead of answering none.
func TestStatsLearnLR9(t *testing.T) {
	merged, after := t0.Add(-time.Hour), 1
	rows := []model.LearnRow{
		{LearnTask: model.LearnTask{TaskID: "alpha-9", Project: projAlpha, Cause: model.RedLint, Count: 6, Threshold: 5,
			Window: 7 * 24 * time.Hour, CreatedAt: t0.Add(-2 * time.Hour), MergeCommit: learnHead, MergedAt: merged, Kind: model.LearnFix, Verdict: model.VerdictEffective},
			State: model.TaskDone, PR: 12, After: &after},
		{LearnTask: model.LearnTask{TaskID: "alpha-3", Project: projAlpha, Cause: model.RedTest, Count: 5, Threshold: 5,
			Window: time.Hour, Dropped: 1, CreatedAt: t0.Add(-3 * time.Hour), Kind: model.LearnFollowUp,
			Parent: "alpha-1"}, State: model.TaskQueued},
	}
	t.Run("LR-9_learn_tasks_with_before_and_after", func(t *testing.T) {
		f := &fakeLearn{rows: rows}
		var got wire.StatsLearn
		if resp := statsGet(t, learnEnv(t, f), "learn", url.Values{paramProject: {projAlpha}}, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("learn = %d %s", resp.StatusCode, resp.Body)
		}
		want := wire.StatsLearn{Project: projAlpha, Tasks: []wire.StatsLearnTask{
			{Task: "alpha-9", Project: projAlpha, Cause: "lint", State: string(model.TaskDone), PR: 12, Before: 6, Threshold: 5,
				WindowSeconds: 7 * 24 * 3600, After: &after, CreatedAt: t0.Add(-2 * time.Hour), MergeCommit: learnHead,
				MergedAt: &merged, Kind: "fix", Verdict: "effective"},
			{Task: "alpha-3", Project: projAlpha, Cause: "test", State: string(model.TaskQueued), Before: 5, Threshold: 5,
				WindowSeconds: 3600, Dropped: 1, CreatedAt: t0.Add(-3 * time.Hour), Kind: "follow_up", Parent: "alpha-1"},
		}}
		if f.project != projAlpha {
			t.Errorf("reader asked for %q, want %s", f.project, projAlpha)
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("answer (-want +got):\n%s", d)
		}
	})
	t.Run("LR-9_none_is_an_empty_list", func(t *testing.T) {
		var got wire.StatsLearn
		if resp := statsGet(t, learnEnv(t, &fakeLearn{}), "learn", url.Values{}, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("learn = %d %s", resp.StatusCode, resp.Body)
		}
		if got.Tasks == nil || len(got.Tasks) != 0 {
			t.Errorf("tasks = %v, want an empty list, not null", got.Tasks)
		}
	})
	t.Run("LR-9_unreadable_store_is_500", func(t *testing.T) {
		f := &fakeLearn{err: errors.New("learn rows unreadable")}
		if resp := statsGet(t, learnEnv(t, f), "learn", url.Values{}, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("learn = %d %s, want 500", resp.StatusCode, resp.Body)
		}
	})
	t.Run("LR-9_without_reader_is_500", func(t *testing.T) {
		if resp := statsGet(t, learnEnv(t, nil), "learn", url.Values{}, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("learn = %d %s, want 500", resp.StatusCode, resp.Body)
		}
	})
}
