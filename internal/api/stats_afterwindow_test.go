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
	"github.com/polandy/fanin/internal/stats"
)

// fakeAfterReader answers a fixed input and records what it was asked for.
type fakeAfterReader struct {
	in      stats.AfterWindowInput
	err     error
	project string
	since   time.Time
}

func (f *fakeAfterReader) AfterWindowData(_ context.Context, project string, since time.Time) (stats.AfterWindowInput, error) {
	f.project, f.since = project, since
	return f.in, f.err
}

func awEnv(t *testing.T, f *fakeAfterReader) *env {
	return newEnvConfig(t, func(c *Config) {
		if f != nil {
			c.AfterWindows = f
		}
		c.ProjectInfo = testProjectInfo
	})
}

// awFixture: alpha's b waits for a, which went green 10 minutes after t0-1h and merged 30 minutes later.
func awFixture() *fakeAfterReader {
	at := func(m int) time.Time { return t0.Add(-time.Hour).Add(time.Duration(m) * time.Minute) }
	ev := func(seq int64, typ model.EventType, task model.TaskID, m int, from, to model.TaskState, attrs model.Attrs) model.Event {
		return model.Event{Seq: seq, Type: typ, Project: projAlpha, TaskID: task, At: at(m), From: from, To: to, Attrs: attrs}
	}
	return &fakeAfterReader{in: stats.AfterWindowInput{
		Edges: []stats.AfterEdge{{Project: projAlpha, Child: "b", Parent: "a"}},
		Events: []model.Event{
			ev(1, model.EventTaskCreated, "a", 0, "", "", nil),
			ev(2, model.EventTaskState, "a", 1, model.TaskQueued, model.TaskGating, nil),
			ev(3, model.EventTaskCreated, "b", 2, "", "", nil),
			ev(4, model.EventGateVerdict, "a", 10, "", "", model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}),
			ev(5, model.EventMerged, "a", 40, "", "", nil),
			ev(6, model.EventTaskState, "a", 40, model.TaskPostMerge, model.TaskDone, nil),
		}}}
}

// TestStatsAfterWindowsSF42: see SCENARIOS SF-42. The route answers the rows and the per-project sums, passes project
// and since on, and fails on an unreadable store instead of answering zero.
func TestStatsAfterWindowsSF42(t *testing.T) {
	green, merged := t0.Add(-50*time.Minute), t0.Add(-20*time.Minute)
	t.Run("SF-42_rows_and_sums", func(t *testing.T) {
		f := awFixture()
		var got wire.StatsAfterWindows
		resp := statsGet(t, awEnv(t, f), "after-windows", url.Values{paramProject: {projAlpha}, "since": {"2d"}}, &got)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("after-windows = %d %s", resp.StatusCode, resp.Body)
		}
		if f.project != projAlpha || !f.since.Equal(t0.Add(-48*time.Hour)) {
			t.Errorf("reader asked for %q since %v, want %s since %v", f.project, f.since, projAlpha, t0.Add(-48*time.Hour))
		}
		want := wire.StatsAfterWindows{Since: t0.Add(-48 * time.Hour), To: t0, Project: projAlpha,
			Edges: []wire.StatsAfterWindowEdge{{Project: projAlpha, Child: "b", Parent: "a", Status: string(stats.AfterEdgeMerged), GreenAt: &green,
				MergedAt: &merged, WindowSeconds: 1800}},
			Projects: []wire.StatsAfterWindowProject{{Project: projAlpha, Edges: 1, Windows: 1, GrossSeconds: 1800,
				UncoveredSeconds: 1800, UnchangedGrossSeconds: 1800, UnchangedUncoveredSeconds: 1800}}}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("answer (-want +got):\n%s", d)
		}
	})
	t.Run("SF-42_default_since_is_14d_and_no_edges_answer_empty_lists", func(t *testing.T) {
		f := &fakeAfterReader{}
		var got wire.StatsAfterWindows
		if resp := statsGet(t, awEnv(t, f), "after-windows", url.Values{}, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("after-windows = %d %s", resp.StatusCode, resp.Body)
		}
		if !f.since.Equal(t0.Add(-14 * 24 * time.Hour)) {
			t.Errorf("since = %v, want 14 days before now", f.since)
		}
		if got.Edges == nil || got.Projects == nil {
			t.Errorf("edges %v, projects %v; want empty lists, not null", got.Edges, got.Projects)
		}
	})
	t.Run("SF-42_bad_since_is_400", func(t *testing.T) {
		for _, since := range []string{"fortnight", "0d", "-2d", "14"} {
			resp := statsGet(t, awEnv(t, &fakeAfterReader{}), "after-windows", url.Values{"since": {since}}, nil)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("since=%q = %d %s, want 400", since, resp.StatusCode, resp.Body)
			}
		}
	})
	t.Run("SF-42_unreadable_store_is_500", func(t *testing.T) {
		f := awFixture()
		f.err = errors.New("events unreadable")
		if resp := statsGet(t, awEnv(t, f), "after-windows", url.Values{}, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("after-windows = %d %s, want 500", resp.StatusCode, resp.Body)
		}
	})
	t.Run("SF-42_without_reader_is_500", func(t *testing.T) {
		if resp := statsGet(t, awEnv(t, nil), "after-windows", url.Values{}, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("after-windows = %d %s, want 500", resp.StatusCode, resp.Body)
		}
	})
}
