package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	horizonFewEvents  = 1000
	horizonManyEvents = 50000
	horizonMaxPages   = 600
	horizonPageSpread = 20
)

// fillEvents appends n daemon events with a detail long enough that the log spans many pages.
func fillEvents(t *testing.T, s *Store, n int) {
	t.Helper()
	ctx := context.Background()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHookStarted, Project: project,
			Detail: strings.Repeat("x", 200)})
		return err
	})
	if _, err := s.db.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (SELECT 2 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO events (type_id, project_id, task_id, run_no, at, detail)
		SELECT e.type_id, e.project_id, e.task_id, e.run_no, e.at, e.detail
		FROM n CROSS JOIN (SELECT * FROM events ORDER BY seq DESC LIMIT 1) e`, n); err != nil {
		t.Fatalf("fill the event log: %v", err)
	}
}

// idleUpdatePages updates a store with n events once, reopens it with a cold cache and counts the pages of an
// update with nothing new.
func idleUpdatePages(t *testing.T, n int) int64 {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	clk := clock.NewManual(t0)
	seed := openStore(t, path, clk)
	createTasks(t, seed, "t1")
	if _, err := seed.RecordCapacity(ctx, []model.HostCapacity{{Host: "h1", Slots: 2, Reachable: true}}); err != nil {
		t.Fatalf("RecordCapacity: %v", err)
	}
	fillEvents(t, seed, n)
	if _, err := seed.UpdateStats(ctx); err != nil {
		t.Fatalf("first UpdateStats: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, clk, WithPageCount())
	if err != nil {
		t.Fatal(err)
	}
	closeOnCleanup(t, s)
	return pagesOf(t, s, func() error {
		_, err := s.UpdateStats(ctx)
		return err
	})
}

// TestStatsIdleUpdatePagesSF63 covers SCENARIOS SF-63: an update with nothing to derive does not walk the event log.
func TestStatsIdleUpdatePagesSF63(t *testing.T) {
	few, many := idleUpdatePages(t, horizonFewEvents), idleUpdatePages(t, horizonManyEvents)
	t.Logf("PageReads: %d with %d events, %d with %d", few, horizonFewEvents, many, horizonManyEvents)
	if few == 0 || few > horizonMaxPages || many > horizonMaxPages {
		t.Errorf("PageReads = %d and %d, want 1 to %d", few, many, horizonMaxPages)
	}
	if d := many - few; d > horizonPageSpread || d < -horizonPageSpread {
		t.Errorf("PageReads differ by %d, want at most %d", d, horizonPageSpread)
	}
}

// horizonAndLastEvent reads the stored slot horizon and the time of the latest event in the whole log.
func horizonAndLastEvent(t *testing.T, s *Store) (horizon, last int64) {
	t.Helper()
	if err := s.db.QueryRowContext(context.Background(), `SELECT (SELECT slot_horizon FROM stats_state WHERE id = 1),
		(SELECT COALESCE(MAX(at), 0) FROM events)`).Scan(&horizon, &last); err != nil {
		t.Fatalf("read the horizon: %v", err)
	}
	return horizon, last
}

// TestStatsHorizonSF63 covers SCENARIOS SF-63: the horizon read from the watermark on equals the latest event time of
// the whole log.
func TestStatsHorizonSF63(t *testing.T) {
	ctx := context.Background()
	appendAt := func(t *testing.T, s *Store, at time.Time) {
		t.Helper()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHookStarted, Project: project, At: at})
			return err
		})
	}
	check := func(t *testing.T, s *Store) {
		t.Helper()
		if _, err := s.UpdateStats(ctx); err != nil {
			t.Fatalf("UpdateStats: %v", err)
		}
		horizon, last := horizonAndLastEvent(t, s)
		if last == 0 || horizon != last {
			t.Errorf("horizon = %d, want the latest event time %d", horizon, last)
		}
	}
	for _, tc := range []struct {
		name string
		at   []time.Time
	}{
		{"new_later_event", []time.Time{t0.Add(3 * time.Hour)}},
		{"new_earlier_event", []time.Time{t0.Add(-time.Hour)}},
		{"no_new_event", nil},
	} {
		t.Run("SF-63_"+tc.name, func(t *testing.T) {
			s, _ := slotRig(t)
			appendAt(t, s, t0.Add(time.Hour))
			check(t, s)
			for _, at := range tc.at {
				appendAt(t, s, at)
			}
			check(t, s)
		})
	}
	t.Run("SF-63_fresh_store", func(t *testing.T) {
		s, _ := slotRig(t)
		appendAt(t, s, t0.Add(time.Hour))
		appendAt(t, s, t0.Add(time.Minute))
		check(t, s)
	})
}

// TestStatsHorizonUnreadableSF63 covers SCENARIOS SF-63: an events table whose times cannot be read fails the update and
// moves neither the watermark nor the horizon.
func TestStatsHorizonUnreadableSF63(t *testing.T) {
	ctx := context.Background()
	s, _ := slotRig(t)
	if _, err := s.UpdateStats(ctx); err != nil {
		t.Fatal(err)
	}
	seq, _, err := s.StatsState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	horizon, _ := horizonAndLastEvent(t, s)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHookStarted, Project: project})
		return err
	})
	if _, err := s.db.ExecContext(ctx, `ALTER TABLE events RENAME COLUMN at TO gone`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateStats(ctx); err == nil || !strings.Contains(err.Error(), "read the last event time") {
		t.Errorf("UpdateStats = %v, want an error reading the last event time", err)
	}
	gotSeq, _, err := s.StatsState(ctx)
	var gotHorizon int64
	herr := s.db.QueryRowContext(ctx, `SELECT slot_horizon FROM stats_state WHERE id = 1`).Scan(&gotHorizon)
	if d := cmp.Diff([]int64{seq, horizon}, []int64{gotSeq, gotHorizon}); d != "" || err != nil || herr != nil {
		t.Errorf("watermark and horizon moved (%v, %v):\n%s", err, herr, d)
	}
}
