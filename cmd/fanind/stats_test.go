package main

import (
	"bytes"
	"context"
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
		st := storetest.Open(t, clock.NewManual(time.Unix(0, 0)))
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		updated := make(chan struct{}, 8)
		if err := startStats(ctx, st, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
			func() { updated <- struct{}{} }); err != nil {
			t.Fatalf("startStats = %v", err)
		}
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: project, Title: "t", Shape: model.ShapePR})
		})
		if err != nil {
			t.Fatal(err)
		}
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
		st := storetest.Open(t, clock.NewManual(time.Unix(0, 0)))
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := startStats(context.Background(), st, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), nil); err == nil {
			t.Error("startStats on a closed store = nil, want an error")
		}
	})
}
