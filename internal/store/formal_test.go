package store

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const formalMigration = "0083_formal_results.sql"

func formalResult(run, area, outcome string) model.FormalResult {
	return model.FormalResult{RunID: model.RunID(run), Area: area, Project: project, Outcome: outcome, Tool: "tla",
		ToolVersion: "1.8", Bounds: "3 runs", Counterexample: json.RawMessage(`["a","b"]`),
		StateGraph: json.RawMessage(`{"nodes":[1]}`), SyncCommit: "abc1234", HeadSHA: "def5678"}
}

func recordFormal(t *testing.T, s *Store, rs ...model.FormalResult) error {
	t.Helper()
	return s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
		for _, r := range rs {
			if err := tx.RecordFormalResult(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

// TestFormalResults covers SCENARIOS FV-12: results per run and area with checked_at from the clock.
func TestFormalResults(t *testing.T) {
	ctx := context.Background()
	t.Run("FV-12_a_result_round_trips_with_checked_at_from_the_clock", func(t *testing.T) {
		s, _ := newStore(t)
		want := formalResult("r1", "gate-loop", "violation")
		if err := recordFormal(t, s, want); err != nil {
			t.Fatal(err)
		}
		got, err := s.FormalResultsByRun(ctx, "r1")
		if err != nil || len(got) != 1 {
			t.Fatalf("FormalResultsByRun = %v, %v", got, err)
		}
		want.CheckedAt = t0
		if diff := cmp.Diff(want, got[0]); diff != "" {
			t.Errorf("result mismatch (-want +got):\n%s", diff)
		}
	})
	t.Run("FV-12_the_project_view_keeps_the_latest_result_per_area", func(t *testing.T) {
		s, clk := newStore(t)
		if err := recordFormal(t, s, formalResult("r1", "gate-loop", "pass"), formalResult("r1", "sched", "pass")); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Minute)
		if err := recordFormal(t, s, formalResult("r2", "gate-loop", "stale")); err != nil {
			t.Fatal(err)
		}
		got, err := s.FormalResultsByProject(ctx, project)
		if err != nil || len(got) != 2 {
			t.Fatalf("FormalResultsByProject = %v, %v", got, err)
		}
		if got[0].Area != "gate-loop" || got[0].Outcome != "stale" || got[1].Area != "sched" || got[1].Outcome != "pass" {
			t.Errorf("latest per area = %+v", got)
		}
		if other, err := s.FormalResultsByProject(ctx, projectB); err != nil || len(other) != 0 {
			t.Errorf("other project = %v, %v; want none", other, err)
		}
	})
	t.Run("FV-12_over_limit_data_is_refused_naming_the_limit", func(t *testing.T) {
		s, _ := newStore(t)
		big := formalResult("r1", "a", "violation")
		big.Counterexample = json.RawMessage(`"` + strings.Repeat("x", model.FormalCounterexampleMax) + `"`)
		err := recordFormal(t, s, big)
		if !errors.Is(err, ErrFormalTooLarge) || !strings.Contains(err.Error(), "FormalCounterexampleMax") {
			t.Errorf("counterexample over the limit: %v", err)
		}
		big = formalResult("r1", "a", "pass")
		big.StateGraph = json.RawMessage(`"` + strings.Repeat("x", model.FormalStateGraphMax) + `"`)
		err = recordFormal(t, s, big)
		if !errors.Is(err, ErrFormalTooLarge) || !strings.Contains(err.Error(), "FormalStateGraphMax") {
			t.Errorf("state graph over the limit: %v", err)
		}
		if got, err := s.FormalResultsByRun(ctx, "r1"); err != nil || len(got) != 0 {
			t.Errorf("refused data was stored: %v, %v", got, err)
		}
	})
	t.Run("FV-12_an_unknown_outcome_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		if err := recordFormal(t, s, formalResult("r1", "a", "maybe")); err == nil || !strings.Contains(err.Error(), "outcome \"maybe\" is unknown") {
			t.Errorf("unknown outcome: %v", err)
		}
	})
	t.Run("FV-12_invalid_json_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		bad := formalResult("r1", "a", "violation")
		bad.StateGraph = json.RawMessage(`{nope`)
		if err := recordFormal(t, s, bad); err == nil || !strings.Contains(err.Error(), "state graph is not valid JSON") {
			t.Errorf("invalid JSON: %v", err)
		}
	})
	t.Run("FV-12_a_closed_store_is_an_error_never_an_empty_answer", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.FormalResultsByRun(ctx, "r1"); err == nil {
			t.Error("FormalResultsByRun on a closed store answered nil")
		}
		if _, err := s.FormalResultsByProject(ctx, project); err == nil {
			t.Error("FormalResultsByProject on a closed store answered nil")
		}
	})
}

// TestFormalResultsMigration covers SCENARIOS FV-12: the migration applies on a database that already holds data.
func TestFormalResultsMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	before := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationFS, migrationDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= formalMigration {
			continue
		}
		data, err := fs.ReadFile(migrationFS, migrationDir+"/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		before[migrationDir+"/"+e.Name()] = &fstest.MapFile{Data: data}
	}
	old, err := open(ctx, path, clock.NewManual(t0), before)
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	insertPreRankTask(t, old, "t1", project, "", false, t0)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
	if err != nil {
		t.Fatalf("open with the migration: %v", err)
	}
	closeOnCleanup(t, s)
	if err := recordFormal(t, s, formalResult("r1", "a", "pass")); err != nil {
		t.Fatalf("record after the migration: %v", err)
	}
	if _, err := s.Task(ctx, "t1"); err != nil {
		t.Errorf("existing task lost: %v", err)
	}
}
