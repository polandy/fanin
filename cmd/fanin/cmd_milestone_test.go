package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
)

func TestRenderMilestones(t *testing.T) {
	ms := []wire.Milestone{
		{ID: "alpha-m1", Project: projAlpha, Title: "search", State: "active", Done: 2, Total: 5, Dropped: 1,
			ForecastDays: 1.5},
		{ID: "alpha-m2", Project: projAlpha, Title: "export", State: "planned", Total: 3, ForecastDays: -1},
		{ID: "omega-m1", Project: "omega", Title: "login", State: "accepting", Done: 4, Total: 4},
	}
	tests := []struct {
		name, project, want string
	}{
		{"MS-14_status_lines_of_one_project", "alpha",
			overviewIndent + "milestone alpha-m1 active, 2/5 done, 1 dropped, ~1.5 days: search\n" +
				overviewIndent + "milestone alpha-m2 planned, 0/3 done, no forecast: export\n"},
		{"MS-14_accepting_shows_no_forecast", "omega",
			overviewIndent + "milestone omega-m1 accepting, 4/4 done: login\n"},
		{"MS-14_a_project_without_milestones_renders_nothing", "gamma", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, renderMilestones(ms, tc.project)); diff != "" {
				t.Errorf("renderMilestones(%s) (-want +got):\n%s", tc.project, diff)
			}
		})
	}
}
