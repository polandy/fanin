package store

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

var errWaitedOnStats = errors.New("the transition waited for the connection the stats update holds")

// duringDerive runs UpdateStats and, while its derivation is in progress, fn in a goroutine. fn must finish
// without waiting for a store connection; a wait cancels it and fails the update with errWaitedOnStats.
func duringDerive(t *testing.T, s *Store, fn func(ctx context.Context) error) (StatsResult, error) {
	t.Helper()
	return s.updateStats(context.Background(), func() error {
		waits := s.db.Stats().WaitCount
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- fn(ctx) }()
		for {
			select {
			case err := <-done:
				return err
			default:
			}
			if s.db.Stats().WaitCount > waits {
				cancel()
				return errors.Join(errWaitedOnStats, <-done)
			}
			runtime.Gosched()
		}
	})
}

// TestStatsUpdateLeavesTheWriterFree covers SCENARIOS SF-35.
func TestStatsUpdateLeavesTheWriterFree(t *testing.T) {
	ctx := context.Background()
	t.Run("SF-35_a_transition_commits_while_the_stats_derive", func(t *testing.T) {
		s := statsRig(t)
		res, err := duringDerive(t, s, func(ctx context.Context) error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t2")) })
		})
		if err != nil || res.Tasks != 1 {
			t.Fatalf("UpdateStats with a transition during the derivation = %+v, %v; want 1 task, nil", res, err)
		}
		if _, ok, err := s.TaskFacts(ctx, "t2"); ok || err != nil {
			t.Fatalf("facts of t2 after the update that missed it = %v, %v; want none", ok, err)
		}
		if res, err := s.UpdateStats(ctx); err != nil || res.Tasks != 1 {
			t.Fatalf("next UpdateStats = %+v, %v; want t2", res, err)
		}
		if _, ok, err := s.TaskFacts(ctx, "t2"); !ok || err != nil {
			t.Errorf("facts of t2 after the next update = %v, %v; want them", ok, err)
		}
	})
	t.Run("SF-35_a_booking_during_the_derivation_is_derived_next_time", func(t *testing.T) {
		s := statsRig(t)
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatal(err)
		}
		before, _, err := s.TaskFacts(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		book := func(ctx context.Context) error {
			return s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				return tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: "t1", RunID: statsRunID,
					Model: "m", Phase: model.PhaseFix, Label: "fix", TokenCount: model.TokenCount{Input: 7000}})
			})
		}
		if err := book(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := duringDerive(t, s, book); err != nil {
			t.Fatalf("UpdateStats with a booking during the derivation = %v", err)
		}
		if res, err := s.UpdateStats(ctx); err != nil || res.Tasks != 1 {
			t.Fatalf("next UpdateStats = %+v, %v; want t1 again", res, err)
		}
		after, _, err := s.TaskFacts(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := after.BillableTokens-before.BillableTokens, 2*(model.TokenCount{Input: 7000}).Billable(); got != want {
			t.Errorf("billable tokens grew by %d, want %d (both bookings)", got, want)
		}
	})
	t.Run("SF-35_a_rebuild_during_the_derivation_aborts_the_update", func(t *testing.T) {
		s := statsRig(t)
		_, err := duringDerive(t, s, func(ctx context.Context) error {
			_, err := s.RebuildStats(ctx)
			return err
		})
		if !errors.Is(err, ErrStatsMoved) {
			t.Fatalf("UpdateStats with a rebuild during the derivation = %v, want ErrStatsMoved", err)
		}
		if _, ok, err := s.TaskFacts(ctx, "t1"); !ok || err != nil {
			t.Errorf("facts of t1 after the rebuild = %v, %v; want the rebuild's", ok, err)
		}
	})
	t.Run("SF-35_a_failed_write_leaves_facts_and_watermark_and_the_writer_free", func(t *testing.T) {
		failing := true
		boom := errors.New("boom")
		path := filepath.Join(t.TempDir(), "fanin.db")
		seedFresh(t, path)
		s, err := Open(ctx, path, clock.NewManual(t0), WithWriteHook(func(_ int, op string) error {
			if failing && op == "UpdateStats" {
				return boom
			}
			return nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		closeOnCleanup(t, s)
		createTasks(t, s, "t1")
		if _, err := s.UpdateStats(ctx); !errors.Is(err, boom) {
			t.Fatalf("UpdateStats with a failing write = %v, want boom", err)
		}
		seq, _, err := s.StatsState(ctx)
		if _, ok, ferr := s.TaskFacts(ctx, "t1"); seq != 0 || ok || err != nil || ferr != nil {
			t.Fatalf("after a failed write: watermark %d (%v), facts %v (%v); want 0, none", seq, err, ok, ferr)
		}
		createTasks(t, s, "t2")
		failing = false
		if res, err := s.UpdateStats(ctx); err != nil || res.Tasks != 2 {
			t.Errorf("UpdateStats after the failure = %+v, %v; want both tasks", res, err)
		}
	})
}
