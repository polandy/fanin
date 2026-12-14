package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify/formal"
)

const (
	fAreaGate  = "gate-loop"
	fBounds    = "3 runs"
	fSync      = "abc1234"
	fTool      = "tla"
	fViolation = "violation"
)

type fakeCoverage struct {
	recs []formal.Record
	err  error
}

func (f fakeCoverage) Properties(_ context.Context, project string) ([]formal.Record, error) {
	if project != projAlpha {
		return nil, ErrFormalUnknownProject
	}
	return f.recs, f.err
}

// brokenFormal is a store whose reads fail.
type brokenFormal struct{}

var errFormalStore = errors.New("disk gone")

func (brokenFormal) FormalResultsByRun(context.Context, model.RunID) ([]model.FormalResult, error) {
	return nil, errFormalStore
}
func (brokenFormal) FormalResultsByProject(context.Context, string) ([]model.FormalResult, error) {
	return nil, errFormalStore
}

func formalEnv(t *testing.T, cov FormalCoverage, fs func(*store.Store) FormalStore) *env {
	t.Helper()
	return newEnvConfig(t, func(c *Config) {
		st := c.Source.(*store.Store)
		c.Formal, c.FormalCoverage = fs(st), cov
	})
}

func seedFormal(t *testing.T, e *env) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.RecordFormalResult(ctx, model.FormalResult{RunID: "r1", Area: fAreaGate, Project: projAlpha,
			Outcome: fViolation, Tool: fTool, ToolVersion: "1.8", Bounds: fBounds,
			Counterexample: json.RawMessage(`["tick","tick"]`), StateGraph: json.RawMessage(`{"nodes":[{"id":"s0","label":"init"}],"edges":[]}`),
			SyncCommit: fSync, HeadSHA: "def5678"})
	})
}

var formalRec = formal.Record{Area: fAreaGate, Property: "gate_loop_liveness", Statement: "gating leads to a read",
	Harm: "a run hangs", Tool: fTool, ToolVersion: "1.7.4", Bounds: fBounds, SyncCommit: fSync, Files: []string{"internal/gate/*.go"},
	Functions: []string{"fireGate"}}

// TestFormalRoutes covers SCENARIOS FV-13: the read-only formal views per project and per run.
func TestFormalRoutes(t *testing.T) {
	asStore := func(s *store.Store) FormalStore { return s }
	t.Run("FV-13_the_project_route_lists_properties_with_the_latest_result", func(t *testing.T) {
		e := formalEnv(t, fakeCoverage{recs: []formal.Record{formalRec}}, asStore)
		seedFormal(t, e)
		var got wire.FormalProject
		r := e.do(t, http.MethodGet, apiPrefix+"projects/"+projAlpha+"/formal", ownerToken, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %s", r.StatusCode, r.Body)
		}
		if err := json.Unmarshal(r.Body, &got); err != nil {
			t.Fatal(err)
		}
		p := got.Properties[0]
		want := wire.FormalProperty{Area: fAreaGate, Property: "gate_loop_liveness", Statement: formalRec.Statement,
			Harm: formalRec.Harm, Tool: fTool, ToolVersion: "1.7.4", Bounds: fBounds, SyncCommit: fSync,
			Coverage: []string{"internal/gate/*.go"}, Functions: []string{"fireGate"}, Outcome: fViolation, RunID: "r1", CheckedAt: p.CheckedAt}
		if diff := cmp.Diff(want, p); diff != "" || p.CheckedAt == nil {
			t.Errorf("property mismatch (-want +got):\n%s", diff)
		}
	})
	t.Run("FV-13_a_stale_outcome_sets_the_stale_flag_and_no_result_leaves_it_empty", func(t *testing.T) {
		other := formalRec
		other.Area, other.Property = "sched", "p2"
		e := formalEnv(t, fakeCoverage{recs: []formal.Record{formalRec, other}}, asStore)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.RecordFormalResult(ctx, model.FormalResult{RunID: "r1", Area: fAreaGate, Project: projAlpha, Outcome: "stale"})
		})
		var got wire.FormalProject
		r := e.do(t, http.MethodGet, apiPrefix+"projects/"+projAlpha+"/formal", ownerToken, nil)
		if err := json.Unmarshal(r.Body, &got); err != nil || len(got.Properties) != 2 {
			t.Fatalf("decode: %v %s", err, r.Body)
		}
		if !got.Properties[0].Stale || got.Properties[1].Stale || got.Properties[1].Outcome != "" {
			t.Errorf("stale flags = %+v", got.Properties)
		}
	})
	t.Run("FV-13_the_run_route_answers_result_steps_and_graph", func(t *testing.T) {
		e := formalEnv(t, fakeCoverage{}, asStore)
		seedFormal(t, e)
		var got wire.FormalRun
		r := e.do(t, http.MethodGet, apiPrefix+"runs/r1/formal", ownerToken, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %s", r.StatusCode, r.Body)
		}
		if err := json.Unmarshal(r.Body, &got); err != nil || len(got.Results) != 1 {
			t.Fatalf("decode: %v %s", err, r.Body)
		}
		res := got.Results[0]
		if diff := cmp.Diff([]string{"tick", "tick"}, res.Counterexample); diff != "" || res.StateGraph == nil || len(res.StateGraph.Nodes) != 1 ||
			res.Outcome != fViolation || res.HeadSHA != "def5678" || !res.CheckedAt.Equal(t0) {
			t.Errorf("result = %+v (%s)", res, diff)
		}
	})
	t.Run("FV-13_an_unknown_project_and_a_run_without_results_are_404", func(t *testing.T) {
		e := formalEnv(t, fakeCoverage{}, asStore)
		for _, path := range []string{"projects/nope/formal", "runs/none/formal"} {
			if r := e.do(t, http.MethodGet, apiPrefix+path, ownerToken, nil); r.StatusCode != http.StatusNotFound {
				t.Errorf("%s = %d, want 404", path, r.StatusCode)
			}
		}
	})
	t.Run("FV-13_an_unreadable_store_or_coverage_is_a_500_never_an_empty_ok", func(t *testing.T) {
		broken := func(*store.Store) FormalStore { return brokenFormal{} }
		e := formalEnv(t, fakeCoverage{recs: []formal.Record{formalRec}}, broken)
		for _, path := range []string{"projects/" + projAlpha + "/formal", "runs/r1/formal"} {
			if r := e.do(t, http.MethodGet, apiPrefix+path, ownerToken, nil); r.StatusCode != http.StatusInternalServerError {
				t.Errorf("%s = %d, want 500", path, r.StatusCode)
			}
		}
		e = formalEnv(t, fakeCoverage{err: errors.New("git gone")}, asStore)
		if r := e.do(t, http.MethodGet, apiPrefix+"projects/"+projAlpha+"/formal", ownerToken, nil); r.StatusCode != http.StatusInternalServerError {
			t.Errorf("unreadable coverage = %d, want 500", r.StatusCode)
		}
	})
	t.Run("FV-13_a_corrupt_stored_counterexample_is_a_500", func(t *testing.T) {
		e := formalEnv(t, fakeCoverage{}, asStore)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.RecordFormalResult(ctx, model.FormalResult{RunID: "r9", Area: "a", Project: projAlpha, Outcome: fViolation,
				Counterexample: json.RawMessage(`{"not":"a list"}`)})
		})
		if r := e.do(t, http.MethodGet, apiPrefix+"runs/r9/formal", ownerToken, nil); r.StatusCode != http.StatusInternalServerError {
			t.Errorf("status %d, want 500", r.StatusCode)
		}
	})
	t.Run("FV-13_without_the_stores_every_route_is_a_500", func(t *testing.T) {
		e := newEnvConfig(t, func(*Config) {})
		for _, path := range []string{"projects/" + projAlpha + "/formal", "runs/r1/formal"} {
			if r := e.do(t, http.MethodGet, apiPrefix+path, ownerToken, nil); r.StatusCode != http.StatusInternalServerError {
				t.Errorf("%s = %d, want 500", path, r.StatusCode)
			}
		}
	})
}

// TestFormalCorruptGraph covers SCENARIOS FV-13: a stored graph that is no {nodes, edges} object is a 500.
func TestFormalCorruptGraph(t *testing.T) {
	e := formalEnv(t, fakeCoverage{}, func(s *store.Store) FormalStore { return s })
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.RecordFormalResult(ctx, model.FormalResult{RunID: "r8", Area: "a", Project: projAlpha, Outcome: "model_error",
			StateGraph: json.RawMessage(`[1,2]`)})
	})
	if r := e.do(t, http.MethodGet, apiPrefix+"runs/r8/formal", ownerToken, nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", r.StatusCode)
	}
}
