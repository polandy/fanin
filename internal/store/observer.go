package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Observer receives the durations the store measures on its clock.
type Observer interface {
	// StoreWait is the time a transaction waited for the write connection (SCENARIOS OB-35).
	StoreWait(d time.Duration)
	// TaskStateLeft is the time a task spent in state, called after the commit of a transition out of it
	// (SCENARIOS OB-33).
	TaskStateLeft(state model.TaskState, d time.Duration)
}

// RowCountTables are the tables RowCounts counts (SCENARIOS OB-36).
var RowCountTables = []string{"tasks", "events", tableTelemetry, "runs"}

// stateLeft is a state a transition leaves and the time the task spent in it.
type stateLeft struct {
	State model.TaskState
	For   time.Duration
}

type nopObserver struct{}

func (nopObserver) StoreWait(time.Duration)                      {}
func (nopObserver) TaskStateLeft(model.TaskState, time.Duration) {}

// SetObserver sends the write waits and the states tasks leave to o from now on; nil stops it.
func (s *Store) SetObserver(o Observer) {
	if o == nil {
		s.observe.Store(nil)
		return
	}
	s.observe.Store(&o)
}

func (s *Store) observer() Observer {
	if o := s.observe.Load(); o != nil {
		return *o
	}
	return nopObserver{}
}

// observeLeft reports the states a committed transaction left.
func (s *Store) observeLeft(left []stateLeft) {
	o := s.observer()
	for _, l := range left {
		o.TaskStateLeft(l.State, l.For)
	}
}

// stageLeft stages the time task spent in its state: since its last task_state event into it, else since it was
// created.
func (t *Tx) stageLeft(ctx context.Context, task model.Task) error {
	since := task.CreatedAt
	ev, err := t.LastTaskEvent(ctx, task.ID, model.EventTaskState)
	switch {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return err
	case ev.To != task.State:
		return nil
	default:
		since = ev.At
	}
	t.left = append(t.left, stateLeft{State: task.State, For: t.now.Sub(since)})
	return nil
}

// RowCounts counts the rows of each table in RowCountTables on the reader connection (SCENARIOS OB-36).
func (s *Store) RowCounts(ctx context.Context) (map[string]int64, error) {
	out := make(map[string]int64, len(RowCountTables))
	for _, table := range RowCountTables {
		var n int64
		if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			return nil, fmt.Errorf("store: count the rows of %s in %s: %w", table, s.path, err)
		}
		out[table] = n
	}
	return out, nil
}
