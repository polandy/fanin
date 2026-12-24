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

// fakeCauses answers cur for the window ending at t0 and prev for the one before.
type fakeCauses struct {
	cur, prev model.CauseStats
	err       error
	projects  []string
}

func (f *fakeCauses) StatsCauses(_ context.Context, project string, _, to time.Time) (model.CauseStats, error) {
	f.projects = append(f.projects, project)
	if to.Equal(t0) {
		return f.cur, f.err
	}
	return f.prev, f.err
}

func causesEnv(t *testing.T, f *fakeCauses) *env {
	return newEnvConfig(t, func(c *Config) {
		c.Projects = fixed([]string{projAlpha, projBeta})
		if f != nil {
			c.Causes = f
		}
	})
}

// TestStatsCausesRouteSF91: see SCENARIOS SF-91. Rows carry both rates and a status; an unreadable store is a 500.
func TestStatsCausesRouteSF91(t *testing.T) {
	since := t0.Add(-30 * 24 * time.Hour)
	stats := func(lint, test int) model.CauseStats {
		return model.CauseStats{Gated: 50, Oldest: since, AnswersFrom: since, Counts: []model.CauseCount{
			{Key: "red:lint", Tasks: lint, Events: lint}, {Key: "red:test", Tasks: test, Events: test}}}
	}
	t.Run("SF-91_a_regressed_and_an_improved_row", func(t *testing.T) {
		f := &fakeCauses{cur: stats(20, 5), prev: stats(10, 15)}
		var got wire.StatsCauses
		if resp := statsGet(t, causesEnv(t, f), "causes", url.Values{paramProject: {projAlpha}}, &got); resp.StatusCode != http.StatusOK {
			t.Fatalf("causes = %d %s", resp.StatusCode, resp.Body)
		}
		rate := func(v float64) *float64 { return &v }
		want := wire.StatsCauses{Range: "7d", Project: projAlpha, From: t0.Add(-7 * 24 * time.Hour), To: t0,
			AnswersFrom: &since, Gated: 50, PreviousGated: 50, Rows: []wire.StatsCauseRow{
				{Key: "red:lint", Tasks: 20, Rate: rate(40), PreviousTasks: 10, PreviousRate: rate(20), Status: "regressed"},
				{Key: "red:test", Tasks: 5, Rate: rate(10), PreviousTasks: 15, PreviousRate: rate(30), Status: "improved"},
			}}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("answer (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]string{projAlpha, projAlpha}, f.projects); d != "" {
			t.Errorf("projects read (-want +got):\n%s", d)
		}
	})
	t.Run("SF-91_no_events_is_an_empty_list", func(t *testing.T) {
		var got wire.StatsCauses
		statsGet(t, causesEnv(t, &fakeCauses{}), "causes", url.Values{}, &got)
		if got.Rows == nil || len(got.Rows) != 0 || got.AnswersFrom != nil {
			t.Errorf("answer = %+v, want empty rows and no answers_from", got)
		}
	})
	for _, tc := range []struct {
		name string
		f    *fakeCauses
		q    url.Values
		want int
	}{
		{"unreadable_store", &fakeCauses{err: errors.New("disk gone")}, url.Values{}, http.StatusInternalServerError},
		{"without_reader", nil, url.Values{}, http.StatusInternalServerError},
		{"unknown_range", &fakeCauses{}, url.Values{paramRange: {"3w"}}, http.StatusBadRequest},
		{"unknown_project", &fakeCauses{}, url.Values{paramProject: {nope}}, http.StatusBadRequest},
	} {
		t.Run("SF-91_"+tc.name, func(t *testing.T) {
			if resp := statsGet(t, causesEnv(t, tc.f), "causes", tc.q, nil); resp.StatusCode != tc.want {
				t.Errorf("causes = %d %s, want %d", resp.StatusCode, resp.Body, tc.want)
			}
		})
	}
}
