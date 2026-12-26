package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// LoopState is what the scheduler keeps of one open task between its steps, so a restart resumes the task where
// it was (see SCENARIOS SP-18). The store does not read Gate or Phase. Held and Merging have no column: the stored
// task phase keeps them, and every read gives them back from it (SCENARIOS RP-52).
type LoopState struct {
	TaskID model.TaskID
	// Gate is the JSON of the gate's wait state; nil when there is none.
	Gate json.RawMessage
	// Phase names the gate work in flight; empty when none.
	Phase string
	// ReviewHead is the head fanin's review last posted on.
	ReviewHead string
	// Held marks a merge a hold paused: the phase merge_locked.
	Held bool
	// GoStands is the owner's go that the next green gate merges on.
	GoStands bool
	// Merging marks a merge in flight: the phase merging.
	Merging bool
	// ReadyHead is the green PR head the merge rule or a go allowed to merge.
	ReadyHead string
	// AskedHead is the green PR head the owner is asked about; a go makes it the ReadyHead.
	AskedHead string
	// GoHead is the PR head the owner's go was given for; only that head merges on it.
	GoHead string
	// GatedHead is the PR head of the last gate turn started for the task.
	GatedHead string
	// ReviewFails counts the failed fanin review runs on ReviewFailHead.
	ReviewFailHead string
	ReviewFails    int
	// Repairs counts the reconcile repairs per reason since the task's last real event.
	Repairs   []Repair
	UpdatedAt time.Time
}

// Repair is how often the reconciliation pass repaired one reason on a task, and when it did last (SCENARIOS WD-11).
type Repair struct {
	Reason string    `json:"reason"`
	N      int       `json:"n"`
	At     time.Time `json:"at"`
	// Looped marks a reason that was escalated to the owner; no repair follows.
	Looped bool `json:"looped,omitempty"`
}

// Equal reports whether r and o are the same count.
func (r Repair) Equal(o Repair) bool {
	return r.Reason == o.Reason && r.N == o.N && r.At.Equal(o.At) && r.Looped == o.Looped
}

// loopFlags are the loop state fields the stored phase keeps instead of a column (SCENARIOS RP-52).
type loopFlags struct{ merging, held bool }

// SetLoopState writes the loop state of its task, replacing the one before; it appends no event. Held and Merging
// go into the phase this transaction derives; without a phaser they are not kept.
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
	repairs, err := encodeRepairs(l.Repairs)
	if err != nil {
		return fmt.Errorf("store: write the loop state of task %s: %w", l.TaskID, err)
	}
	_, err = t.tx.ExecContext(ctx, `INSERT INTO task_loop (task_id, gate_state, gate_phase, review_head,
		go_stands, ready_head, asked_head, go_head, gated_head, review_fail_head, review_fails, repairs, updated_at, has_loop)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (task_id) DO UPDATE SET has_loop = 1, gate_state = excluded.gate_state, gate_phase = excluded.gate_phase,
		review_head = excluded.review_head, go_stands = excluded.go_stands,
		ready_head = excluded.ready_head, asked_head = excluded.asked_head, go_head = excluded.go_head,
		gated_head = excluded.gated_head,
		review_fail_head = excluded.review_fail_head, review_fails = excluded.review_fails,
		repairs = excluded.repairs, updated_at = excluded.updated_at`,
		l.TaskID, string(l.Gate), l.Phase, l.ReviewHead, boolDB(l.GoStands),
		l.ReadyHead, l.AskedHead, l.GoHead, l.GatedHead, l.ReviewFailHead, l.ReviewFails, repairs, toDB(t.now))
	if err != nil {
		return fmt.Errorf("store: write the loop state of task %s: %w", l.TaskID, err)
	}
	if t.flags == nil {
		t.flags = map[model.TaskID]loopFlags{}
	}
	t.flags[l.TaskID] = loopFlags{merging: l.Merging, held: l.Held}
	t.touch(l.TaskID)
	return nil
}

// DropLoopState deletes the loop state of task and keeps its facts in a fresh row; a task without one is fine.
func (t *Tx) DropLoopState(ctx context.Context, task model.TaskID) error {
	vals := make([]any, len(factColumns))
	ptrs := make([]any, len(factColumns))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	cols := strings.Join(factColumns, ", ")
	err := t.tx.QueryRowContext(ctx, `DELETE FROM task_loop WHERE task_id = ? RETURNING `+cols, task).Scan(ptrs...)
	delete(t.flags, task)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	t.touch(task)
	if err == nil {
		_, err = t.tx.ExecContext(ctx, `INSERT INTO task_loop (task_id, updated_at, `+cols+`) VALUES (?, ?`+
			strings.Repeat(", ?", len(factColumns))+`)`, append([]any{task, toDB(t.now)}, vals...)...)
	}
	if err != nil {
		return fmt.Errorf("store: drop the loop state of task %s: %w", task, err)
	}
	return nil
}

// loopSelect reads the stored loop states with their task's phase, the rows scanLoop reads.
const loopSelect = `SELECT l.task_id, l.gate_state, l.gate_phase, l.review_head, l.go_stands, l.ready_head, l.asked_head,
	l.go_head, l.gated_head, l.review_fail_head, l.review_fails, l.repairs, l.updated_at, COALESCE(t.phase, '')
	FROM task_loop l LEFT JOIN tasks t ON t.id = l.task_id WHERE l.has_loop = 1`

// LoopStates returns every stored loop state, by task ID; a gate state that is not JSON is ErrCorrupt.
func (s *Store) LoopStates(ctx context.Context) ([]LoopState, error) {
	rows, err := s.db.QueryContext(ctx, loopSelect+` ORDER BY l.task_id`)
	if err != nil {
		return nil, fmt.Errorf("store: read the loop states: %w", err)
	}
	out, err := scanAll(rows, scanLoop)
	if err != nil {
		return nil, fmt.Errorf("store: read the loop states: %w", err)
	}
	return out, nil
}

// scanLoop reads one row of loopSelect; Merging and Held come from the task's stored phase (SCENARIOS RP-52).
func scanLoop(r scanner) (LoopState, error) {
	var (
		l                    LoopState
		gate, repairs, phase string
		goes, updated        int64
	)
	if err := r.Scan(&l.TaskID, &gate, &l.Phase, &l.ReviewHead, &goes, &l.ReadyHead, &l.AskedHead, &l.GoHead,
		&l.GatedHead, &l.ReviewFailHead, &l.ReviewFails, &repairs, &updated, &phase); err != nil {
		return l, err
	}
	l.Merging, l.Held = phase == string(model.PhaseMerging), phase == string(model.PhaseMergeLocked)
	if gate != "" {
		if !json.Valid([]byte(gate)) {
			return l, fmt.Errorf("%w: gate state of task %s is not JSON", ErrCorrupt, l.TaskID)
		}
		l.Gate = json.RawMessage(gate)
	}
	var derr error
	if l.Repairs, derr = decodeRepairs(repairs); derr != nil {
		return l, fmt.Errorf("%w: repairs of task %s: %w", ErrCorrupt, l.TaskID, derr)
	}
	l.GoStands, l.UpdatedAt = goes != 0, fromDB(updated)
	return l, nil
}

func encodeRepairs(r []Repair) (string, error) {
	if len(r) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("encode the repairs: %w", err)
	}
	return string(raw), nil
}

func decodeRepairs(s string) ([]Repair, error) {
	if s == "" {
		return nil, nil
	}
	var r []Repair
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return nil, fmt.Errorf("decode the repairs %q: %w", s, err)
	}
	return r, nil
}

func boolDB(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
