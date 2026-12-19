package intake

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/storetest"
)

// lanesService is an intake over alpha as a serial_parallel lanes project with a ui lane and the default lane backend.
func lanesService(t *testing.T) *Service {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].Serial, cfg.Projects[0].SerialParallel = true, config.SerialParallelLanes
	cfg.Projects[0].Lanes = []config.Lane{{Name: "ui", Paths: []string{"internal/api/web/**"}}, {Name: laneBackend}}
	return New(cfg, storetest.Open(t, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))))
}

// see SCENARIOS CH-65: intake stores the owner's lane, else the lane the allowed_paths derive.
func TestEnqueueLane(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		req   TaskRequest
		want  string
		error string
	}{
		{name: "CH-65_ui_paths_derive_the_ui_lane", req: TaskRequest{Project: projGH, Task: "a",
			AllowedPaths: []string{"internal/api/web/app.js", "docs/user/operation.md"}}, want: "ui"},
		{name: "CH-65_other_paths_derive_the_default_lane", req: TaskRequest{Project: projGH, Task: "a",
			AllowedPaths: []string{"internal/sched/**"}}, want: laneBackend},
		{name: "CH-65_no_allowed_paths_take_the_default_lane", req: TaskRequest{Project: projGH, Task: "a"},
			want: laneBackend},
		{name: "CH-65_the_owners_lane_wins", req: TaskRequest{Project: projGH, Task: "a", Lane: "ui",
			AllowedPaths: []string{"internal/sched/**"}}, want: "ui"},
		{name: "CH-65_an_unknown_lane_queues_nothing", req: TaskRequest{Project: projGH, Task: "a", Lane: "web"},
			error: "ui, backend"},
		{name: "CH-65_a_lane_in_a_project_without_lanes_queues_nothing", req: TaskRequest{Project: projGitea,
			Task: "a", Lane: "ui"}, error: "runs no lanes"},
		{name: "CH-65_a_project_without_lanes_stores_none", req: TaskRequest{Project: projGitea, Task: "a",
			AllowedPaths: []string{"internal/api/web/**"}}, want: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := lanesService(t).Enqueue(ctx, c.req)
			if c.error != "" {
				if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.error) {
					t.Errorf("Enqueue = %v, want ErrInvalid naming %q", err, c.error)
				}
				return
			}
			if err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			if got.Lane != c.want {
				t.Errorf("lane = %q, want %q", got.Lane, c.want)
			}
		})
	}
}

// laneBackend is the default lane of the intake lane tests.
const laneBackend = "backend"
