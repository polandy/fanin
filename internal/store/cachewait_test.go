package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestCacheWaitInputsSF47: see SCENARIOS SF-47. The read returns the whole event log, runs and ledger of every task
// with an event inside the window, and nothing for a task without one.
func TestCacheWaitInputsSF47(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "a")
	awEvent(t, s, model.EventQuestionAsked, "a", -300, "", "", `{"kind":"real"}`)
	awEvent(t, s, model.EventQuestionAnswered, "a", 10, "", "", `{"kind":"real"}`)
	awEvent(t, s, model.EventQuestionAsked, "b", -3000, "", "", `{"kind":"real"}`)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO token_usage (project, task_id, run_id, shape, model, phase, label,
		input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq, model_calls)
		VALUES (?, 'a', 'a-1', 'pr', 'm', 'implementation', 'x', 1, 2, 3, 4, 0, ?, NULL, 7)`, project, toDB(t0)); err != nil {
		t.Fatal(err)
	}
	got, err := s.CacheWaitInputs(ctx, t0.Add(-time.Hour), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Task != "a" || len(got[0].Events) != 3 {
		t.Fatalf("CacheWaitInputs = %+v; want only task a with its three events", got)
	}
	want := []model.LedgerRow{{RunID: "a-1", Phase: model.PhaseImplementation, Model: "m", Calls: 7,
		Count: model.TokenCount{Input: 1, CacheCreation: 2, CacheRead: 3, Output: 4}}}
	if diff := cmp.Diff(want, got[0].Ledger); diff != "" {
		t.Errorf("ledger (-want +got):\n%s", diff)
	}
}

// TestCacheWaitInputsUnreadableSF47: see SCENARIOS SF-47. An unreadable store is an error, never an empty answer.
func TestCacheWaitInputsUnreadableSF47(t *testing.T) {
	s, _ := newStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CacheWaitInputs(context.Background(), t0.Add(-time.Hour), t0.Add(time.Hour)); err == nil {
		t.Errorf("CacheWaitInputs on a closed store = %v, nil; want an error", got)
	}
}
