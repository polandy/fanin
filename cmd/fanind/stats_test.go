package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// TestStatsUpdater covers SCENARIOS SF-8: the facts follow committed events without a timer, and a store that
// cannot be read stops the start.
func TestStatsUpdater(t *testing.T) {
	t.Run("SF-8_an_event_commit_updates_the_facts", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		st := storetest.Open(t, clk)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		updated := make(chan struct{}, 8)
		if err := startStats(ctx, st, clk, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), quietLoops(t),
			func() { updated <- struct{}{} }); err != nil {
			t.Fatalf("startStats = %v", err)
		}
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "t", Shape: model.ShapePR})
		})
		if err != nil {
			t.Fatal(err)
		}
		clk.Advance(statsMinInterval)
		for {
			<-updated
			if _, ok, err := st.TaskFacts(ctx, "t1"); err != nil {
				t.Fatalf("TaskFacts: %v", err)
			} else if ok {
				return
			}
		}
	})
	t.Run("SF-8_an_unreadable_store_stops_the_start", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		st := storetest.Open(t, clk)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := startStats(context.Background(), st, clk, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), quietLoops(t), nil); err == nil {
			t.Error("startStats on a closed store = nil, want an error")
		}
	})
}

// TestStatsUpdatesCoalesce covers SCENARIOS SF-36: commits within the minimum interval share one update.
func TestStatsUpdatesCoalesce(t *testing.T) {
	t.Run("SF-36_many_commits_make_one_update_per_interval", func(t *testing.T) {
		clk := clock.NewManual(time.Unix(0, 0))
		st := storetest.Open(t, clk)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		updated := make(chan struct{}, 64)
		if err := startStats(ctx, st, clk, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), quietLoops(t),
			func() { updated <- struct{}{} }); err != nil {
			t.Fatalf("startStats = %v", err)
		}
		<-updated
		const commits = 20
		for i := range commits {
			err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateTask(ctx, model.Task{ID: model.TaskID(fmt.Sprintf("t%d", i)), Project: project,
					Title: "t", Shape: model.ShapePR})
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		clk.Advance(statsMinInterval)
		<-updated
		if _, ok, err := st.TaskFacts(ctx, model.TaskID(fmt.Sprintf("t%d", commits-1))); !ok || err != nil {
			t.Fatalf("facts of the last task after one update = %v, %v; want them", ok, err)
		}
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "last", Project: project, Title: "t", Shape: model.ShapePR})
		})
		if err != nil {
			t.Fatal(err)
		}
		clk.Advance(statsMinInterval)
		<-updated
		if n := len(updated); n != 0 {
			t.Errorf("%d commits made %d extra updates, want 1 update per interval", commits, n)
		}
	})
}

// TestReleaseMarkerSF40: see SCENARIOS SF-40. fanind records a release marker for its build at start; a restart of the
// same build records none, a different build one more.
func TestReleaseMarkerSF40(t *testing.T) {
	ctx := t.Context()
	clk := clock.NewManual(time.Unix(1000, 0))
	st := storetest.Open(t, clk)
	for i, step := range []struct {
		version string
		want    int
	}{{"v1", 1}, {"v1", 1}, {"v2", 2}} {
		clk.Advance(time.Minute)
		if err := recordRelease(ctx, st, step.version, "abc", slog.New(slog.DiscardHandler)); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		ms, err := st.StatsMarkers(ctx, time.Time{}, clk.Now())
		if err != nil || len(ms) != step.want {
			t.Fatalf("step %d: markers = %+v, %v; want %d", i, ms, err, step.want)
		}
	}
}
