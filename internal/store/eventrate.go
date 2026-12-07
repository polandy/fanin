package store

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// EventRate is how many events of one type the log holds in a window.
type EventRate struct {
	Type  model.EventType
	Count int
}

// EventTop is the project and task with most events of one type in a window.
type EventTop struct {
	Project string
	TaskID  model.TaskID
	Count   int
}

// firstSeqAt returns the lowest sequence number whose event is at or after since, or the one past the newest when
// none is. Sequence and time grow together, so a bisection over the primary key finds it without a scan.
func (s *Store) firstSeqAt(ctx context.Context, since time.Time) (int64, error) {
	last, err := s.LastEventSeq(ctx)
	if err != nil {
		return 0, err
	}
	if last == 0 {
		return 1, nil
	}
	lo, hi := int64(0), last+1
	for lo < hi {
		mid := lo + (hi-lo)/2
		var at int64
		err := s.db.QueryRowContext(ctx, `SELECT at FROM events WHERE seq >= ? ORDER BY seq LIMIT 1`, mid).Scan(&at)
		if err != nil {
			return 0, fmt.Errorf("store: read the event time at seq %d: %w", mid, err)
		}
		if fromDB(at).Before(since) {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, nil
}

// EventRates counts the events at or after since per type, most frequent first.
func (s *Store) EventRates(ctx context.Context, since time.Time) ([]EventRate, error) {
	from, err := s.firstSeqAt(ctx, since)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT type, COUNT(*) FROM events WHERE seq >= ? GROUP BY type`, from)
	if err != nil {
		return nil, fmt.Errorf("store: count events since %s: %w", since.Format(time.RFC3339), err)
	}
	defer rows.Close()
	var out []EventRate
	for rows.Next() {
		var r EventRate
		var typ string
		if err := rows.Scan(&typ, &r.Count); err != nil {
			return nil, fmt.Errorf("store: scan event counts: %w", err)
		}
		r.Type = model.EventType(typ)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read event counts: %w", err)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Type < out[j].Type
	})
	return out, nil
}

// TopEventSource returns the task with most events of type typ at or after since; none is ErrNotFound.
func (s *Store) TopEventSource(ctx context.Context, typ model.EventType, since time.Time) (EventTop, error) {
	from, err := s.firstSeqAt(ctx, since)
	if err != nil {
		return EventTop{}, err
	}
	var top EventTop
	var id string
	err = s.db.QueryRowContext(ctx, `SELECT project, task_id, COUNT(*) AS n FROM events WHERE type = ? AND seq >= ?
		GROUP BY project, task_id ORDER BY n DESC, project, task_id LIMIT 1`, string(typ), from).Scan(&top.Project, &id, &top.Count)
	if err != nil {
		return EventTop{}, notFound(err, "events of type", string(typ))
	}
	top.TaskID = model.TaskID(id)
	return top, nil
}

// RecordEventRateExceeded appends an event_rate_exceeded with detail.
func (s *Store) RecordEventRateExceeded(ctx context.Context, detail string) error {
	return s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventRateExceeded, Detail: detail})
		return err
	})
}
