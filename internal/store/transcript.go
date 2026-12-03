package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// AddTranscript books what a cumulative transcript reading of run id added since the last reading of its session
// on the run's current phase, one row per model and thread (SCENARIOS OB-8), and returns the tokens it booked. A
// reading below the last is refused.
func (t *Tx) AddTranscript(ctx context.Context, id model.RunID, tr model.Transcript) (model.TokenCount, error) {
	if err := tr.Validate(); err != nil {
		return model.TokenCount{}, fmt.Errorf("%w: transcript of run %q: %w", ErrInvalid, id, err)
	}
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return model.TokenCount{}, err
	}
	cur, err := t.currentPhase(ctx, id)
	if err != nil {
		return model.TokenCount{}, err
	}
	var sum model.TokenCount
	booked := false
	for _, g := range tr.Groups {
		last, err := t.lastTranscript(ctx, id, tr.Session, g)
		if err != nil {
			return model.TokenCount{}, err
		}
		d := model.TranscriptGroup{Calls: g.Calls - last.Calls, LateCalls: g.LateCalls - last.LateCalls,
			TokenCount: model.TokenCount{Input: g.Input - last.Input, CacheCreation: g.CacheCreation - last.CacheCreation,
				CacheRead: g.CacheRead - last.CacheRead, Output: g.Output - last.Output}}
		if d.Calls < 0 || d.LateCalls < 0 || d.Input < 0 || d.CacheCreation < 0 || d.CacheRead < 0 || d.Output < 0 {
			return model.TokenCount{}, fmt.Errorf("%w: transcript %q of run %q shrank for model %q (subagent %t); send the cumulative "+
				"reading", ErrInvalid, tr.Session, id, g.Model, g.Subagent)
		}
		if d == (model.TranscriptGroup{}) {
			continue
		}
		err = t.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: run.TaskID, RunID: id, Model: g.Model,
			Phase: cur.phase, Label: cur.label, TokenCount: d.TokenCount, ModelCalls: d.Calls, LateCalls: d.LateCalls,
			Subagent: g.Subagent})
		if err != nil {
			return model.TokenCount{}, err
		}
		if err := t.setTranscript(ctx, id, tr.Session, g); err != nil {
			return model.TokenCount{}, err
		}
		sum = sum.Add(d.TokenCount)
		booked = true
	}
	if !booked {
		return sum, nil
	}
	cur.read = true
	return sum, t.setPhase(ctx, id, cur)
}

// AddUnreadTranscript books one missing reading on the run's current phase when the worker could not read its
// transcript; later unread readings of the same phase add none.
func (t *Tx) AddUnreadTranscript(ctx context.Context, id model.RunID) error {
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	cur, err := t.currentPhase(ctx, id)
	if err != nil {
		return err
	}
	if cur.read {
		return nil
	}
	err = t.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: run.TaskID, RunID: id, Phase: cur.phase,
		Label: cur.label, Missing: 1})
	if err != nil {
		return err
	}
	cur.read = true
	return t.setPhase(ctx, id, cur)
}

func (t *Tx) lastTranscript(ctx context.Context, id model.RunID, session string,
	g model.TranscriptGroup) (model.TranscriptGroup, error) {
	var last model.TranscriptGroup
	err := t.tx.QueryRowContext(ctx, `SELECT calls, late_calls, input_tokens, cache_creation_tokens,
		cache_read_tokens, output_tokens FROM run_transcript WHERE run_id = ? AND session = ? AND model = ?
		AND subagent = ?`, string(id), session, g.Model, g.Subagent).
		Scan(&last.Calls, &last.LateCalls, &last.Input, &last.CacheCreation, &last.CacheRead, &last.Output)
	if errors.Is(err, sql.ErrNoRows) {
		return model.TranscriptGroup{}, nil
	}
	if err != nil {
		return model.TranscriptGroup{}, fmt.Errorf("store: read the last transcript reading of run %q: %w", id, err)
	}
	return last, nil
}

func (t *Tx) setTranscript(ctx context.Context, id model.RunID, session string, g model.TranscriptGroup) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO run_transcript (run_id, session, model, subagent, calls, late_calls,
		input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, session, model, subagent) DO UPDATE SET calls = excluded.calls,
		late_calls = excluded.late_calls, input_tokens = excluded.input_tokens,
		cache_creation_tokens = excluded.cache_creation_tokens, cache_read_tokens = excluded.cache_read_tokens,
		output_tokens = excluded.output_tokens`, string(id), session, g.Model, g.Subagent, g.Calls, g.LateCalls,
		g.Input, g.CacheCreation, g.CacheRead, g.Output)
	if err != nil {
		return fmt.Errorf("store: keep the transcript reading of run %q: %w", id, err)
	}
	return nil
}
