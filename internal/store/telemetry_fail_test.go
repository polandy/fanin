package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS SQ-17: an unreadable or corrupt telemetry row is an error, never an empty answer.
func TestTelemetryReadFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("SQ-17_a_row_without_a_project_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Quiet(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.AddTelemetry(ctx, model.Telemetry{RunID: "r1", Kind: model.TelemetryHeartbeat})
		})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("AddTelemetry without project = %v, want ErrInvalid", err)
		}
	})
	t.Run("SQ-17_a_corrupt_kind_or_attrs_is_ErrCorrupt", func(t *testing.T) {
		for name, row := range map[string][2]string{
			"kind":  {"bogus", "{}"},
			"attrs": {string(model.TelemetryTokenUsage), "not json"},
		} {
			t.Run(name, func(t *testing.T) {
				s, _ := newStore(t)
				if _, err := s.db.ExecContext(ctx, `INSERT INTO telemetry (at, project, task_id, run_id, kind, attrs)
					VALUES (1, ?, 't1', 'r1', ?, ?)`, project, row[0], row[1]); err != nil {
					t.Fatal(err)
				}
				if _, err := s.TaskTelemetry(ctx, "t1"); !errors.Is(err, ErrCorrupt) {
					t.Fatalf("TaskTelemetry = %v, want ErrCorrupt", err)
				}
			})
		}
	})
	t.Run("SQ-18_a_corrupt_daily_kind_is_ErrCorrupt", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO telemetry_daily (day, kind, project, run_id, model, count,
			input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, missing)
			VALUES ('2026-12-01', 'bogus', ?, '', '', 1, 0, 0, 0, 0, 0)`, project); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TelemetryDaily(ctx); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("TelemetryDaily = %v, want ErrCorrupt", err)
		}
	})
	t.Run("SQ-17_reads_on_a_closed_store_fail", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.db.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.TaskTelemetry(ctx, "t1"); err == nil {
			t.Error("TaskTelemetry on a closed store: want an error")
		}
		if _, _, err := s.LastSeen(ctx, "r1"); err == nil {
			t.Error("LastSeen on a closed store: want an error")
		}
		if _, err := s.TelemetryDaily(ctx); err == nil {
			t.Error("TelemetryDaily on a closed store: want an error")
		}
	})
}
