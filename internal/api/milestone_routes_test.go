package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	msID    = "alpha-m1"
	msTask  = "alpha-2"
	msTitle = "search"
)

// newMilestoneServer serves the milestone routes over a real store and milestone service; alpha has milestones.
func newMilestoneServer(t *testing.T) (*client.Client, *store.Store) {
	t.Helper()
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	cfg := config.Config{Projects: []config.Project{
		{Name: projAlpha, Milestones: &config.Milestones{Acceptance: "run the e2e suite"}},
		{Name: "beta"},
	}}
	own := owner.New(st, &recordingDeliverer{}, nil)
	ms := milestone.New(cfg, st, own, clk)
	own.SetMilestones(ms)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured),
		Owner: own, Milestones: ms})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.New(srv.URL, ownerToken, nil), st
}

func addTask(t *testing.T, st *store.Store, task model.Task) {
	t.Helper()
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, task)
	}); err != nil {
		t.Fatalf("CreateTask %s: %v", task.ID, err)
	}
}

func wantStatus(t *testing.T, what string, err error, code string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), code) {
		t.Errorf("%s: err = %v; want %s", what, err, code)
	}
}

// TestMilestoneRoutes covers SCENARIOS MS-1, MS-3, MS-4, MS-13 and MS-14 over HTTP.
func TestMilestoneRoutes(t *testing.T) {
	ctx := context.Background()
	t.Run("MS-1_add_and_MS-14_list_show_and_snapshot", func(t *testing.T) {
		c, st := newMilestoneServer(t)
		m, err := c.AddMilestone(ctx, wire.MilestoneRequest{Project: projAlpha, Title: msTitle, Goal: "find docs"})
		if err != nil || m.ID != msID || m.State != string(model.MilestonePlanned) {
			t.Fatalf("AddMilestone = %+v, %v; want alpha-m1 planned", m, err)
		}
		addTask(t, st, model.Task{ID: msTask, Project: projAlpha, Title: msTitle, Shape: model.ShapePR,
			State: model.TaskBacklog, Milestone: msID, Size: model.SizeL})
		list, err := c.Milestones(ctx, projAlpha)
		if err != nil || len(list.Milestones) != 1 || list.Milestones[0].Total != 1 || list.Milestones[0].PointsLeft != 4 {
			t.Errorf("Milestones = %+v, %v; want one with 1 task and 4 points", list, err)
		}
		d, err := c.Milestone(ctx, msID)
		if err != nil || len(d.Tasks) != 1 || d.Tasks[0].Milestone != msID || d.Tasks[0].Size != "L" {
			t.Errorf("Milestone = %+v, %v; want its task with milestone and size", d, err)
		}
		snap, err := c.Snapshot(ctx)
		if err != nil || len(snap.Milestones) != 1 || snap.Milestones[0].ID != msID {
			t.Errorf("snapshot milestones = %+v, %v; want alpha-m1", snap.Milestones, err)
		}
	})
	t.Run("MS-1_refusals", func(t *testing.T) {
		c, _ := newMilestoneServer(t)
		_, err := c.AddMilestone(ctx, wire.MilestoneRequest{Project: "beta", Title: "x", Goal: "y"})
		wantStatus(t, "add on a project without milestones", err, "409")
		_, err = c.Milestone(ctx, "alpha-m9")
		wantStatus(t, "unknown milestone", err, "404")
	})
	t.Run("MS-3_propose_asks_and_MS-2_a_second_is_409", func(t *testing.T) {
		c, st := newMilestoneServer(t)
		if _, err := c.AddMilestone(ctx, wire.MilestoneRequest{Project: projAlpha, Title: msTitle, Goal: "g"}); err != nil {
			t.Fatal(err)
		}
		addTask(t, st, model.Task{ID: msTask, Project: projAlpha, Title: msTitle, Shape: model.ShapePR,
			State: model.TaskBacklog, Milestone: msID})
		ack, err := c.ProposeMilestone(ctx, msID)
		if err != nil || !strings.Contains(ack.Detail, "start question") {
			t.Fatalf("ProposeMilestone = %+v, %v; want the start question", ack, err)
		}
		_, err = c.ProposeMilestone(ctx, msID)
		wantStatus(t, "second propose", err, "409")
	})
	t.Run("MS-4_move_task_and_MS-13_close", func(t *testing.T) {
		c, st := newMilestoneServer(t)
		if _, err := c.AddMilestone(ctx, wire.MilestoneRequest{Project: projAlpha, Title: msTitle, Goal: "g"}); err != nil {
			t.Fatal(err)
		}
		addTask(t, st, model.Task{ID: msTask, Project: projAlpha, Title: msTitle, Shape: model.ShapePR})
		to := msID
		if _, err := c.MoveTask(ctx, msTask, wire.TaskMilestoneRequest{Milestone: &to, Size: "S"}); err != nil {
			t.Fatalf("MoveTask: %v", err)
		}
		task, err := st.Task(ctx, msTask)
		if err != nil || task.Milestone != msID || task.Size != model.SizeS || task.State != model.TaskBacklog {
			t.Errorf("moved task = %+v, %v; want backlog in alpha-m1, size S", task, err)
		}
		_, err = c.MoveTask(ctx, msTask, wire.TaskMilestoneRequest{})
		wantStatus(t, "move without a change", err, "409")
		if _, err := c.CloseMilestone(ctx, msID, "dropped"); err != nil {
			t.Fatalf("CloseMilestone: %v", err)
		}
		d, err := c.Milestone(ctx, msID)
		if err != nil || d.Milestone.State != string(model.MilestoneClosed) || d.Milestone.Retro == "" {
			t.Errorf("closed milestone = %+v, %v; want closed with a retro", d.Milestone, err)
		}
		snap, err := c.Snapshot(ctx)
		if err != nil || len(snap.Milestones) != 0 {
			t.Errorf("snapshot milestones = %+v, %v; want none once closed", snap.Milestones, err)
		}
	})
	t.Run("MS-14_without_the_service_the_routes_answer_500", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
			Projects: fixed(configured)})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		c := client.New(srv.URL, ownerToken, nil)
		_, err = c.Milestones(ctx, "")
		wantStatus(t, "list without a service", err, "500")
		snap, err := c.Snapshot(ctx)
		if err != nil || snap.Milestones == nil || len(snap.Milestones) != 0 {
			t.Errorf("snapshot milestones = %#v, %v; want an empty list", snap.Milestones, err)
		}
	})
}
