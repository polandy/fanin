package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// RecordCapacity appends a capacity_changed event for every host in hosts whose slots or reachability differ from
// its last event, in one transaction, and returns how many it appended (SCENARIOS SF-12). A host never recorded
// counts as changed.
func (s *Store) RecordCapacity(ctx context.Context, hosts []stats.HostCapacity) (int, error) {
	for _, h := range hosts {
		if h.Host == "" || h.Slots < 0 {
			return 0, fmt.Errorf("%w: capacity of host %q with %d slots; give a host name and 0 or more slots", ErrInvalid, h.Host, h.Slots)
		}
	}
	var appended int
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		last, err := lastCapacity(ctx, tx)
		if err != nil {
			return err
		}
		appended = 0
		for _, h := range hosts {
			if prev, ok := last[h.Host]; ok && prev == h {
				continue
			}
			ev := model.Event{Type: model.EventCapacityChanged, Detail: fmt.Sprintf("%s: %d slots, reachable %t", h.Host, h.Slots, h.Reachable),
				Attrs: model.Attrs{model.AttrHost: h.Host, model.AttrSlots: strconv.Itoa(h.Slots),
					model.AttrReachable: strconv.FormatBool(h.Reachable)}}
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
			appended++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return appended, nil
}

// lastCapacity is the state each host was last recorded in.
func lastCapacity(ctx context.Context, tx *Tx) (map[string]stats.HostCapacity, error) {
	changes, err := capacityChanges(ctx, tx.tx, 0)
	if err != nil {
		return nil, err
	}
	out := map[string]stats.HostCapacity{}
	for _, c := range changes {
		out[c.Host] = stats.HostCapacity{Host: c.Host, Slots: c.Slots, Reachable: c.Reachable}
	}
	return out, nil
}

// capacityChanges reads the capacity_changed events up to upTo (all when 0) in log order.
func capacityChanges(ctx context.Context, q querier, upTo int64) ([]stats.CapacityChange, error) {
	if upTo == 0 {
		upTo = 1<<63 - 1
	}
	rows, err := q.QueryContext(ctx, `SELECT `+eventColumns+` FROM events WHERE type = ? AND seq <= ? ORDER BY seq`,
		string(model.EventCapacityChanged), upTo)
	if err != nil {
		return nil, fmt.Errorf("store: read the capacity events: %w", err)
	}
	evs, err := scanAll(rows, scanEvent)
	if err != nil {
		return nil, fmt.Errorf("store: read the capacity events: %w", err)
	}
	out := make([]stats.CapacityChange, 0, len(evs))
	for _, ev := range evs {
		slots, err := strconv.Atoi(ev.Attrs[model.AttrSlots])
		if err != nil {
			return nil, corrupt("event", fmt.Sprint(ev.Seq), err)
		}
		out = append(out, stats.CapacityChange{Host: ev.Attrs[model.AttrHost], At: ev.At, Slots: slots,
			Reachable: ev.Attrs[model.AttrReachable] == strconv.FormatBool(true)})
	}
	return out, nil
}

// updateSlots recomputes slot_hourly and slot_class_hourly from the first hour a change since seq can touch up to the time of the last
// event, inside the stats transaction, never before the compaction mark. Tasks are the ones just re-derived. It
// returns the hour it recomputed from; false when there was nothing to compute.
func updateSlots(ctx context.Context, tx *sql.Tx, seq, upTo int64, tasks []model.TaskID) (time.Time, bool, error) {
	var prevNs, horizonNs int64
	if err := tx.QueryRowContext(ctx, `SELECT slot_horizon FROM stats_state WHERE id = 1`).Scan(&prevNs); err != nil {
		return time.Time{}, false, fmt.Errorf("store: read the slot horizon: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(at), 0) FROM events WHERE seq <= ?`, upTo).Scan(&horizonNs); err != nil {
		return time.Time{}, false, fmt.Errorf("store: read the last event time: %w", err)
	}
	horizon := fromDB(max(prevNs, horizonNs))
	if horizon.IsZero() {
		return time.Time{}, false, nil
	}
	changes, err := capacityChanges(ctx, tx, upTo)
	if err != nil {
		return time.Time{}, false, err
	}
	stats.SortChanges(changes)
	since := horizon
	if seq == 0 {
		since = time.Time{}
	} else {
		if prev := fromDB(prevNs); !prev.IsZero() && prev.Before(since) {
			since = prev
		}
		var firstNs int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MIN(at), 0) FROM events WHERE type = ? AND seq > ? AND seq <= ?`,
			string(model.EventCapacityChanged), seq, upTo).Scan(&firstNs); err != nil {
			return time.Time{}, false, fmt.Errorf("store: read the new capacity events: %w", err)
		}
		if first := fromDB(firstNs); !first.IsZero() && first.Before(since) {
			since = first
		}
		for _, id := range tasks {
			var started int64
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MIN(started_at), 0) FROM run_facts WHERE task_id = ? AND started_at > 0`,
				string(id)).Scan(&started); err != nil {
				return time.Time{}, false, fmt.Errorf("store: read the run starts of task %q: %w", id, err)
			}
			if st := fromDB(started); !st.IsZero() && st.Before(since) {
				since = st
			}
		}
	}
	var compactedNs int64
	if err := tx.QueryRowContext(ctx, `SELECT compacted_to FROM stats_state WHERE id = 1`).Scan(&compactedNs); err != nil {
		return time.Time{}, false, fmt.Errorf("store: read the compaction mark: %w", err)
	}
	hourStart := maxTime(since.Truncate(time.Hour), fromDB(compactedNs))
	live, err := runSpans(ctx, tx, hourStart)
	if err != nil {
		return time.Time{}, false, err
	}
	held, err := heldSpans(ctx, tx, hourStart)
	if err != nil {
		return time.Time{}, false, err
	}
	var onHost []stats.RunSpan
	classes := make([]stats.ClassSpan, 0, len(held))
	for _, h := range held {
		if h.host != "" {
			onHost = append(onHost, stats.RunSpan{Host: h.host, Start: h.Start, End: h.End})
		}
		classes = append(classes, h.ClassSpan)
	}
	for _, table := range []string{"slot_hourly", "slot_class_hourly"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE hour >= ?`, toDB(hourStart)); err != nil {
			return time.Time{}, false, fmt.Errorf("store: clear the %s rows: %w", table, err)
		}
	}
	for _, r := range stats.SlotHours(changes, onHost, live, hourStart, horizon) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot_hourly (hour, host, busy_seconds, available_seconds,
			unreachable_seconds, peak_workers) VALUES (?, ?, ?, ?, ?, ?)`, toDB(r.Hour), r.Host, r.Busy, r.Available,
			r.Unreachable, r.Peak); err != nil {
			return time.Time{}, false, fmt.Errorf("store: write the slot hour %s of host %q: %w", r.Hour.Format(time.RFC3339), r.Host, err)
		}
	}
	for _, r := range stats.ClassHours(classes, hourStart, horizon) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot_class_hourly (hour, project, class, busy_seconds)
			VALUES (?, ?, ?, ?)`, toDB(r.Hour), r.Project, string(r.Class), r.Busy); err != nil {
			return time.Time{}, false, fmt.Errorf("store: write the %s slot hour %s of project %q: %w", r.Class,
				r.Hour.Format(time.RFC3339), r.Project, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE stats_state SET slot_horizon = ? WHERE id = 1`, toDB(horizon)); err != nil {
		return time.Time{}, false, fmt.Errorf("store: move the slot horizon: %w", err)
	}
	return hourStart, true, nil
}

// runSpans reads the runs that end at or after from, or have not ended.
func runSpans(ctx context.Context, tx *sql.Tx, from time.Time) ([]stats.RunSpan, error) {
	rows, err := tx.QueryContext(ctx, `SELECT host, started_at, ended_at FROM run_facts WHERE host != '' AND started_at > 0
		AND (ended_at = 0 OR ended_at >= ?) ORDER BY started_at, run_id`, toDB(from))
	if err != nil {
		return nil, fmt.Errorf("store: read the runs for the slot hours: %w", err)
	}
	return scanAll(rows, func(sc scanner) (stats.RunSpan, error) {
		var host string
		var st, en int64
		err := sc.Scan(&host, &st, &en)
		return stats.RunSpan{Host: host, Start: fromDB(st), End: fromDB(en)}, err
	})
}

// heldSpan is a slot span with the host it was held on.
type heldSpan struct {
	stats.ClassSpan
	host string
}

// heldSpans reads the slot spans that end at or after from, or are still held (SCENARIOS SF-32).
func heldSpans(ctx context.Context, tx *sql.Tx, from time.Time) ([]heldSpan, error) {
	rows, err := tx.QueryContext(ctx, `SELECT project, host, class, started_at, ended_at FROM slot_spans
		WHERE ended_at = 0 OR ended_at >= ? ORDER BY started_at, run_id`, toDB(from))
	if err != nil {
		return nil, fmt.Errorf("store: read the slot spans: %w", err)
	}
	return scanAll(rows, func(sc scanner) (heldSpan, error) {
		var (
			h      heldSpan
			class  string
			st, en int64
		)
		if err := sc.Scan(&h.Project, &h.host, &class, &st, &en); err != nil {
			return h, err
		}
		h.Class, h.Start, h.End = stats.SlotClass(class), fromDB(st), fromDB(en)
		return h, nil
	})
}

// SlotClassHourly returns the held slot-seconds of the hours from the hour of from up to to, by hour, project and
// class (SCENARIOS SF-33).
func (s *Store) SlotClassHourly(ctx context.Context, from, to time.Time) ([]stats.ClassHour, error) {
	return slotClassHourly(ctx, s.db, `hour >= ? AND hour < ?`, toDB(from.Truncate(time.Hour)), toDB(to))
}

// slotClassHourly reads the slot class hours that match where, in hour, project and class order.
func slotClassHourly(ctx context.Context, q querier, where string, args ...any) ([]stats.ClassHour, error) {
	rows, err := q.QueryContext(ctx, `SELECT hour, project, class, busy_seconds FROM slot_class_hourly
		WHERE `+where+` ORDER BY hour, project, class`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the slot class hours: %w", err)
	}
	return scanAll(rows, func(sc scanner) (stats.ClassHour, error) {
		var (
			r     stats.ClassHour
			h     int64
			class string
		)
		err := sc.Scan(&h, &r.Project, &class, &r.Busy)
		r.Hour, r.Class = fromDB(h), stats.SlotClass(class)
		return r, err
	})
}

// SlotHourly returns the slot occupancy of the hours from the hour of from up to to, by hour and host.
func (s *Store) SlotHourly(ctx context.Context, from, to time.Time) ([]stats.SlotHour, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hour, host, busy_seconds, available_seconds, unreachable_seconds,
		peak_workers FROM slot_hourly WHERE hour >= ? AND hour < ? ORDER BY hour, host`, toDB(from.Truncate(time.Hour)), toDB(to))
	if err != nil {
		return nil, fmt.Errorf("store: read the slot hours: %w", err)
	}
	return scanAll(rows, func(sc scanner) (stats.SlotHour, error) {
		var r stats.SlotHour
		var h int64
		err := sc.Scan(&h, &r.Host, &r.Busy, &r.Available, &r.Unreachable, &r.Peak)
		r.Hour = fromDB(h)
		return r, err
	})
}
