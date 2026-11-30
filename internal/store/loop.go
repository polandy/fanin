package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// LoopState is what the scheduler keeps of one open task between its steps, so a restart resumes the task where
// it was (see SCENARIOS SP-18). The store does not read Gate or Phase.
type LoopState struct {
	TaskID model.TaskID
	// Gate is the JSON of the gate's wait state; nil when there is none.
	Gate json.RawMessage
	// Phase names the gate work in flight; empty when none.
	Phase string
	// ReviewHead is the head fanin's review last posted on.
	ReviewHead string
	// Held is the detail of the merge a hold paused; empty when none is held.
	Held string
	// GoStands is the owner's go that the next green gate merges on.
	GoStands bool
	// Merging marks a merge in flight.
	Merging bool
	// ReadyHead is the PR head the ready verdict under merge.policy go is for.
	ReadyHead string
	// GoHead is the PR head the owner's go was given for; only that head merges on it.
	GoHead string
	// ReviewFails counts the failed fanin review runs on ReviewFailHead.
	ReviewFailHead string
	ReviewFails    int
	UpdatedAt      time.Time
}

// SetLoopState writes the loop state of its task, replacing the one before; it appends no event.
func (t *Tx) SetLoopState(ctx context.Context, l LoopState) error {
	if l.TaskID == "" {
		return fmt.Errorf("%w: loop state without a task; name the task", ErrInvalid)
	}
	if l.Gate != nil && !json.Valid(l.Gate) {
		return fmt.Errorf("%w: gate state %q of task %s is not JSON; pass the encoded gate.State", ErrInvalid,
			l.Gate, l.TaskID)
	}
	if l.ReviewFails < 0 || l.ReviewFails > 0 && l.ReviewFailHead == "" {
		return fmt.Errorf("%w: %d failed reviews on head %q of task %s; count from 0 and name the head", ErrInvalid,
			l.ReviewFails, l.ReviewFailHead, l.TaskID)
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO task_loop (task_id, gate_state, gate_phase, review_head, held,
		go_stands, merging, ready_head, go_head, review_fail_head, review_fails, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (task_id) DO UPDATE SET gate_state = excluded.gate_state, gate_phase = excluded.gate_phase,
		review_head = excluded.review_head, held = excluded.held, go_stands = excluded.go_stands,
		merging = excluded.merging, ready_head = excluded.ready_head, go_head = excluded.go_head,
		review_fail_head = excluded.review_fail_head, review_fails = excluded.review_fails,
		updated_at = excluded.updated_at`,
		l.TaskID, string(l.Gate), l.Phase, l.ReviewHead, model.CapField(l.Held), boolDB(l.GoStands), boolDB(l.Merging),
		l.ReadyHead, l.GoHead, l.ReviewFailHead, l.ReviewFails, toDB(t.now))
	if err != nil {
		return fmt.Errorf("store: write the loop state of task %s: %w", l.TaskID, err)
	}
	return nil
}

// DropLoopState deletes the loop state of task; a task without one is fine.
func (t *Tx) DropLoopState(ctx context.Context, task model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM task_loop WHERE task_id = ?`, task); err != nil {
		return fmt.Errorf("store: drop the loop state of task %s: %w", task, err)
	}
	return nil
}

// LoopStates returns every stored loop state, by task ID; a gate state that is not JSON is ErrCorrupt.
func (s *Store) LoopStates(ctx context.Context) ([]LoopState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, gate_state, gate_phase, review_head, held, go_stands,
		merging, ready_head, go_head, review_fail_head, review_fails, updated_at FROM task_loop ORDER BY task_id`)
	if err != nil {
		return nil, fmt.Errorf("store: read the loop states: %w", err)
	}
	out, err := scanAll(rows, func(r scanner) (LoopState, error) {
		var (
			l             LoopState
			gate          string
			goes, merging int64
			updated       int64
		)
		if err := r.Scan(&l.TaskID, &gate, &l.Phase, &l.ReviewHead, &l.Held, &goes, &merging, &l.ReadyHead, &l.GoHead,
			&l.ReviewFailHead, &l.ReviewFails, &updated); err != nil {
			return l, err
		}
		if gate != "" {
			if !json.Valid([]byte(gate)) {
				return l, fmt.Errorf("%w: gate state of task %s is not JSON", ErrCorrupt, l.TaskID)
			}
			l.Gate = json.RawMessage(gate)
		}
		l.GoStands, l.Merging, l.UpdatedAt = goes != 0, merging != 0, fromDB(updated)
		return l, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the loop states: %w", err)
	}
	return out, nil
}

func boolDB(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
