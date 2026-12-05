package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// fakeDecider answers every decide call with err or a fixed decision ID.
type fakeDecider struct{ err error }

func (f fakeDecider) Decide(context.Context, model.RunID, string, faninmcp.Decide) (faninmcp.DecideAnswer, error) {
	return faninmcp.DecideAnswer{DecisionID: "d1"}, f.err
}

type queuedFollowUps struct{}

func (queuedFollowUps) QueueFollowUp(context.Context, string, string) (model.TaskID, error) {
	return "alpha-2", nil
}

// newDecisionServer serves the decision routes over a real store with one open decision on a task whose run ended.
func newDecisionServer(t *testing.T, d Decider) (*client.Client, string, string) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	svc := owner.New(st, &recordingDeliverer{}, nil)
	svc.SetFollowUps(queuedFollowUps{})
	var id string
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "compile", Shape: model.ShapePR}); err != nil {
			return err
		}
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Project: projAlpha, Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	}); err != nil {
		t.Fatalf("AddDecision: %v", err)
	}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Owner: svc, Decisions: svc, Decide: d})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.New(srv.URL, ownerToken, nil), srv.URL, id
}

// TestDecisionRoutes covers SCENARIOS OA-42..OA-44 over HTTP: list, confirm, overturn and their refusals.
func TestDecisionRoutes(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-42_list_shows_the_open_decision_and_the_snapshot_carries_it", func(t *testing.T) {
		c, _, _ := newDecisionServer(t, nil)
		ds, err := c.Decisions(ctx, true)
		if err != nil || len(ds.Decisions) != 1 || ds.Decisions[0].State != string(model.DecisionOpen) || ds.Decisions[0].Chosen != 2 {
			t.Fatalf("Decisions = %+v, %v; want one open decision with option 2 chosen", ds, err)
		}
		snap, err := c.Snapshot(ctx)
		if err != nil || len(snap.WorkerDecisions) != 1 {
			t.Fatalf("snapshot worker_decisions = %+v, %v; want the decision", snap.WorkerDecisions, err)
		}
	})
	t.Run("OA-42_confirm_then_OA-43_a_second_resolve_is_409", func(t *testing.T) {
		c, _, id := newDecisionServer(t, nil)
		if _, err := c.ConfirmDecision(ctx, id); err != nil {
			t.Fatalf("ConfirmDecision: %v", err)
		}
		_, err := c.OverturnDecision(ctx, id, "use read")
		if err == nil || !strings.Contains(err.Error(), "409") {
			t.Fatalf("overturn of a confirmed decision = %v, want 409", err)
		}
		open, err := c.Decisions(ctx, true)
		if err != nil || len(open.Decisions) != 0 {
			t.Errorf("open decisions = %+v, %v; want none", open.Decisions, err)
		}
	})
	t.Run("OA-44_overturn_after_the_run_names_the_follow_up", func(t *testing.T) {
		c, _, id := newDecisionServer(t, nil)
		ack, err := c.OverturnDecision(ctx, id, "use read")
		if err != nil || !strings.Contains(ack.Detail, "alpha-2") {
			t.Fatalf("OverturnDecision = %+v, %v; want a detail naming alpha-2", ack, err)
		}
	})
	t.Run("OA-44_failures_are_400_and_404", func(t *testing.T) {
		c, _, id := newDecisionServer(t, nil)
		if _, err := c.OverturnDecision(ctx, id, " "); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("empty correction = %v, want 400", err)
		}
		if _, err := c.ConfirmDecision(ctx, "nope"); err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("unknown decision = %v, want 404", err)
		}
	})
	t.Run("OA-42_without_the_review_the_routes_answer_500", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg, Projects: fixed(configured)})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		if _, err := client.New(srv.URL, ownerToken, nil).Decisions(ctx, false); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("Decisions = %v, want 500", err)
		}
	})
}

// TestDecideRoute covers SCENARIOS OA-40, OA-41: POST /api/v1/runs/{id}/decide with the run token.
func TestDecideRoute(t *testing.T) {
	ctx := context.Background()
	in := faninmcp.Decide{Question: "parse or read?", Chosen: 1, Why: "matches the package", Routine: true,
		Options: []faninmcp.AskOption{{Label: "parse"}, {Label: "read"}}}
	t.Run("OA-40_answers_the_decision_id", func(t *testing.T) {
		_, url, _ := newDecisionServer(t, fakeDecider{})
		c, err := faninmcp.NewClient(url, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Decide(ctx, in)
		if err != nil || got.DecisionID != "d1" {
			t.Fatalf("Decide = %+v, %v; want d1", got, err)
		}
	})
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"OA-41_high_impact_is_409", fmt.Errorf("%w: label security", decide.ErrHighImpact), http.StatusConflict, wire.CodeConflict},
		{"OA-41_not_routine_is_400", decide.ErrNotRoutine, http.StatusBadRequest, wire.CodeBadRequest},
		{"OA-41_invalid_is_400", model.ErrInvalidDecision, http.StatusBadRequest, wire.CodeBadRequest},
		{"OA-41_wrong_token", report.ErrToken, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"OA-41_unreadable_store_is_never_a_decision", errors.New("disk I/O error"), http.StatusInternalServerError, wire.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, url, _ := newDecisionServer(t, fakeDecider{err: tc.err})
			c, err := faninmcp.NewClient(url, "r2", runToken, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Decide(ctx, in)
			wantWorkerError(t, err, tc.status, tc.code)
		})
	}
	t.Run("OA-40_without_the_service", func(t *testing.T) {
		_, url, _ := newDecisionServer(t, nil)
		c, err := faninmcp.NewClient(url, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Decide(ctx, in)
		wantWorkerError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
}
