package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// RecordCapacity appends a capacity_changed event for every host in hosts whose slots or reachability differ from
// its last event, in one transaction, and returns how many it appended (SCENARIOS SF-12). A host never recorded
// counts as changed.
func (s *Store) RecordCapacity(ctx context.Context, hosts []model.HostCapacity) (int, error) {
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
func lastCapacity(ctx context.Context, tx *Tx) (map[string]model.HostCapacity, error) {
	changes, err := capacityChanges(ctx, tx.evq(), 0)
	if err != nil {
		return nil, err
	}
	out := map[string]model.HostCapacity{}
	for _, c := range changes {
		out[c.Host] = model.HostCapacity{Host: c.Host, Slots: c.Slots, Reachable: c.Reachable}
	}
	return out, nil
}

// capacityChanges reads the capacity_changed events up to upTo (all when 0) in log order.
func capacityChanges(ctx context.Context, q eventQuerier, upTo int64) ([]model.CapacityChange, error) {
	if upTo == 0 {
		upTo = 1<<63 - 1
	}
	rows, err := q.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.type_id = `+typeID+` AND e.seq <= ? ORDER BY e.seq`,
		string(model.EventCapacityChanged), upTo)
	if err != nil {
		return nil, fmt.Errorf("store: read the capacity events: %w", err)
	}
	evs, err := q.all(ctx, rows)
	if err != nil {
		return nil, fmt.Errorf("store: read the capacity events: %w", err)
	}
	out := make([]model.CapacityChange, 0, len(evs))
	for _, ev := range evs {
		slots, err := strconv.Atoi(ev.Attrs[model.AttrSlots])
		if err != nil {
			return nil, corrupt("event", fmt.Sprint(ev.Seq), err)
		}
		out = append(out, model.CapacityChange{Host: ev.Attrs[model.AttrHost], At: ev.At, Slots: slots,
			Reachable: ev.Attrs[model.AttrReachable] == strconv.FormatBool(true)})
	}
	return out, nil
}

// slotPlan is the slot_hourly and slot_class_hourly rows from the hour from up to the horizon.
type slotPlan struct {
	from, horizon time.Time
	hours         []model.SlotHour
	classes       []model.ClassHour
}

// planSlots recomputes the slot hours from the first hour a change since seq can touch up to the time of the last
// event, never before the compaction mark, with the plan's tasks in place of their stored rows; nil when there is
// nothing to compute.
func planSlots(ctx context.Context, q querier, p *statsPlan, seq int64) (*slotPlan, error) {
	upTo, prevNs := p.newLast, p.mark.horizon
	// A stored horizon covers the events up to the watermark, so only later ones are read.
	var from, horizonNs int64
	if prevNs > 0 {
		from = p.mark.last
	}
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(at), 0) FROM events WHERE seq > ? AND seq <= ?`,
		from, upTo).Scan(&horizonNs); err != nil {
		return nil, fmt.Errorf("store: read the last event time: %w", err)
	}
	horizon := fromDB(max(prevNs, horizonNs))
	if horizon.IsZero() {
		return nil, nil
	}
	changes, err := capacityChanges(ctx, eventQuerier{querier: q, names: p.names, fill: true}, upTo)
	if err != nil {
		return nil, err
	}
	model.SortChanges(changes)
	written := p.written()
	since := horizon
	if seq == 0 {
		since = time.Time{}
	} else {
		if prev := fromDB(prevNs); !prev.IsZero() && prev.Before(since) {
			since = prev
		}
		var firstNs int64
		if err := q.QueryRowContext(ctx, `SELECT COALESCE(MIN(at), 0) FROM events WHERE type_id = `+typeID+` AND seq > ? AND seq <= ?`,
			string(model.EventCapacityChanged), seq, upTo).Scan(&firstNs); err != nil {
			return nil, fmt.Errorf("store: read the new capacity events: %w", err)
		}
		if first := fromDB(firstNs); !first.IsZero() && first.Before(since) {
			since = first
		}
		for _, d := range p.tasks {
			started, err := firstRunStart(ctx, q, d.id, written[d.id])
			if err != nil {
				return nil, err
			}
			if st := fromDB(started); !st.IsZero() && st.Before(since) {
				since = st
			}
		}
	}
	hourStart := maxTime(since.Truncate(time.Hour), fromDB(p.mark.compacts))
	live, err := runSpans(ctx, q, hourStart, written)
	if err != nil {
		return nil, err
	}
	held, err := heldSpans(ctx, q, hourStart, written)
	if err != nil {
		return nil, err
	}
	var onHost []model.RunSpan
	classes := make([]model.ClassSpan, 0, len(held))
	for _, h := range held {
		onHost = append(onHost, model.RunSpan{Host: countedHost(h.host), Start: h.Start, End: h.End})
		classes = append(classes, h.ClassSpan)
	}
	return &slotPlan{from: hourStart, horizon: horizon, hours: model.SlotHours(changes, onHost, live, hourStart, horizon),
		classes: model.ClassHours(classes, hourStart, horizon)}, nil
}

// firstRunStart is the earliest run start of a task, from d when the plan replaces its rows; 0 when none started.
func firstRunStart(ctx context.Context, q querier, id model.TaskID, d *derivedTask) (int64, error) {
	if d == nil {
		var started int64
		if err := q.QueryRowContext(ctx, `SELECT COALESCE(MIN(started_at), 0) FROM run_facts WHERE task_id = ? AND started_at > 0`,
			string(id)).Scan(&started); err != nil {
			return 0, fmt.Errorf("store: read the run starts of task %q: %w", id, err)
		}
		return started, nil
	}
	var first int64
	for _, r := range d.runs {
		if st := toDB(r.StartedAt); st > 0 && (first == 0 || st < first) {
			first = st
		}
	}
	return first, nil
}

// writeSlots replaces the slot rows from the plan's first hour on and moves the slot horizon; nil writes nothing.
func writeSlots(ctx context.Context, tx *sql.Tx, sp *slotPlan) error {
	if sp == nil {
		return nil
	}
	for _, table := range []string{"slot_hourly", "slot_class_hourly"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE hour >= ?`, toDB(sp.from)); err != nil {
			return fmt.Errorf("store: clear the %s rows: %w", table, err)
		}
	}
	for _, r := range sp.hours {
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot_hourly (hour, host, busy_seconds, available_seconds,
			unreachable_seconds, peak_workers) VALUES (?, ?, ?, ?, ?, ?)`, toDB(r.Hour), r.Host, r.Busy, r.Available,
			r.Unreachable, r.Peak); err != nil {
			return fmt.Errorf("store: write the slot hour %s of host %q: %w", r.Hour.Format(time.RFC3339), r.Host, err)
		}
	}
	for _, r := range sp.classes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot_class_hourly (hour, project, class, busy_seconds)
			VALUES (?, ?, ?, ?)`, toDB(r.Hour), r.Project, string(r.Class), r.Busy); err != nil {
			return fmt.Errorf("store: write the %s slot hour %s of project %q: %w", r.Class,
				r.Hour.Format(time.RFC3339), r.Project, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE stats_state SET slot_horizon = ? WHERE id = 1`, toDB(sp.horizon)); err != nil {
		return fmt.Errorf("store: move the slot horizon: %w", err)
	}
	return nil
}

// spanAt orders spans by start, then run, as the stored reads do.
type spanAt struct {
	start int64
	run   string
}

func (a spanAt) compare(b spanAt) int {
	return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.run, b.run))
}

// endsFrom says whether a span that ends at end (0 while open) reaches from.
func endsFrom(end, from int64) bool { return end == 0 || end >= from }

// runSpans reads the runs that end at or after from, or have not ended, with the runs of written in place of
// their stored rows.
func runSpans(ctx context.Context, q querier, from time.Time, written map[model.TaskID]*derivedTask) ([]model.RunSpan, error) {
	type row struct {
		at   spanAt
		task model.TaskID
		span model.RunSpan
	}
	rows, err := q.QueryContext(ctx, `SELECT task_id, run_id, host, started_at, ended_at FROM run_facts
		WHERE started_at > 0 AND (ended_at = 0 OR ended_at >= ?) ORDER BY started_at, run_id`, toDB(from))
	if err != nil {
		return nil, fmt.Errorf("store: read the runs for the slot hours: %w", err)
	}
	stored, err := scanAll(rows, func(sc scanner) (row, error) {
		var r row
		var task string
		var en int64
		err := sc.Scan(&task, &r.at.run, &r.span.Host, &r.at.start, &en)
		r.task, r.span.Start, r.span.End = model.TaskID(task), fromDB(r.at.start), fromDB(en)
		return r, err
	})
	if err != nil {
		return nil, err
	}
	all := make([]row, 0, len(stored))
	for _, r := range stored {
		if written[r.task] == nil {
			all = append(all, r)
		}
	}
	for _, d := range written {
		for _, rf := range d.runs {
			st, en := toDB(rf.StartedAt), toDB(rf.EndedAt)
			if st > 0 && endsFrom(en, toDB(from)) {
				all = append(all, row{at: spanAt{st, string(rf.RunID)}, span: model.RunSpan{Host: rf.Host,
					Start: fromDB(st), End: fromDB(en)}})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b row) int { return a.at.compare(b.at) })
	out := make([]model.RunSpan, len(all))
	for i, r := range all {
		out[i] = r.span
		out[i].Host = countedHost(r.span.Host)
	}
	return out, nil
}

// countedHost is the host the slot measures count a run on.
func countedHost(host string) string { return cmp.Or(host, model.LocalHost) }

// heldSpan is a slot span with the host it was held on.
type heldSpan struct {
	model.ClassSpan
	host string
}

// heldSpans reads the slot spans that end at or after from, or are still held (SCENARIOS SF-32), with the spans of
// written in place of their stored rows.
func heldSpans(ctx context.Context, q querier, from time.Time, written map[model.TaskID]*derivedTask) ([]heldSpan, error) {
	type row struct {
		at   spanAt
		task model.TaskID
		span heldSpan
	}
	rows, err := q.QueryContext(ctx, `SELECT task_id, run_id, project, host, class, started_at, ended_at FROM slot_spans
		WHERE ended_at = 0 OR ended_at >= ? ORDER BY started_at, run_id`, toDB(from))
	if err != nil {
		return nil, fmt.Errorf("store: read the slot spans: %w", err)
	}
	stored, err := scanAll(rows, func(sc scanner) (row, error) {
		var (
			r           row
			task, class string
			en          int64
		)
		if err := sc.Scan(&task, &r.at.run, &r.span.Project, &r.span.host, &class, &r.at.start, &en); err != nil {
			return r, err
		}
		r.task = model.TaskID(task)
		r.span.Class, r.span.Start, r.span.End = model.SlotClass(class), fromDB(r.at.start), fromDB(en)
		return r, nil
	})
	if err != nil {
		return nil, err
	}
	all := make([]row, 0, len(stored))
	for _, r := range stored {
		if written[r.task] == nil {
			all = append(all, r)
		}
	}
	for _, d := range written {
		for _, rf := range d.runs {
			for _, sp := range rf.Spans {
				st, en := toDB(sp.Start), toDB(sp.End)
				if !endsFrom(en, toDB(from)) {
					continue
				}
				h := heldSpan{host: rf.Host}
				h.Project, h.Class, h.Start, h.End = rf.Project, sp.Class, fromDB(st), fromDB(en)
				all = append(all, row{at: spanAt{st, string(rf.RunID)}, span: h})
			}
		}
	}
	slices.SortStableFunc(all, func(a, b row) int { return a.at.compare(b.at) })
	out := make([]heldSpan, len(all))
	for i, r := range all {
		out[i] = r.span
	}
	return out, nil
}

// SlotClassHourly returns the held slot-seconds of the hours from the hour of from up to to, by hour, project and
// class (SCENARIOS SF-33).
func (s *Store) SlotClassHourly(ctx context.Context, from, to time.Time) ([]model.ClassHour, error) {
	return slotClassHourly(ctx, s.db, `hour >= ? AND hour < ?`, toDB(from.Truncate(time.Hour)), toDB(to))
}

// slotClassHourly reads the slot class hours that match where, in hour, project and class order.
func slotClassHourly(ctx context.Context, q querier, where string, args ...any) ([]model.ClassHour, error) {
	rows, err := q.QueryContext(ctx, `SELECT hour, project, class, busy_seconds FROM slot_class_hourly
		WHERE `+where+` ORDER BY hour, project, class`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the slot class hours: %w", err)
	}
	return scanAll(rows, func(sc scanner) (model.ClassHour, error) {
		var (
			r     model.ClassHour
			h     int64
			class string
		)
		err := sc.Scan(&h, &r.Project, &class, &r.Busy)
		r.Hour, r.Class = fromDB(h), model.SlotClass(class)
		return r, err
	})
}

// SlotHourly returns the slot occupancy of the hours from the hour of from up to to, by hour and host.
func (s *Store) SlotHourly(ctx context.Context, from, to time.Time) ([]model.SlotHour, error) {
	return slotHourly(ctx, s.db, toDB(from.Truncate(time.Hour)), toDB(to))
}

// slotHourly reads the host slot hours at lo <= hour < hi, by hour and host.
func slotHourly(ctx context.Context, q querier, lo, hi int64) ([]model.SlotHour, error) {
	rows, err := q.QueryContext(ctx, `SELECT hour, host, busy_seconds, available_seconds, unreachable_seconds,
		peak_workers FROM slot_hourly WHERE hour >= ? AND hour < ? ORDER BY hour, host`, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: read the slot hours: %w", err)
	}
	return scanAll(rows, func(sc scanner) (model.SlotHour, error) {
		var r model.SlotHour
		var h int64
		err := sc.Scan(&h, &r.Host, &r.Busy, &r.Available, &r.Unreachable, &r.Peak)
		r.Hour = fromDB(h)
		return r, err
	})
}
