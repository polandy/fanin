package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/storetest"
)

func TestBackfillCostAtStart(t *testing.T) {
	t.Run("OB-14_an_empty_ledger_starts_and_logs_the_count", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(time.Unix(0, 0)))
		var buf bytes.Buffer
		if err := backfillCost(context.Background(), st, slog.New(slog.NewTextHandler(&buf, nil))); err != nil {
			t.Fatalf("backfillCost = %v", err)
		}
		if !strings.Contains(buf.String(), "renamed=0") || !strings.Contains(buf.String(), "priced=0") {
			t.Errorf("log %q does not name renamed and priced counts", buf.String())
		}
	})

	t.Run("OB-14_an_unreadable_ledger_stops_the_start", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(time.Unix(0, 0)))
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		err := backfillCost(context.Background(), st, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
		if err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("backfillCost on a closed store = %v, want an error", err)
		}
	})
}
