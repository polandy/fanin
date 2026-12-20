package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"github.com/polandy/fanin/internal/model"
)

// The run_no of an event row (SCENARIOS SQ-45): a positive value is the run's number within the event's task.
const (
	// runNoNone is an event without a run.
	runNoNone = 0
	// runNoOther is an event whose run id names no run of its task; event_run_ids keeps the id.
	runNoOther = -1
)

// The dictionary tables of the event row.
const (
	typeDict    = "event_types"
	projectDict = "projects"
)

// runIDExpr reads the run id of the event row e back from its run_no.
const runIDExpr = `CASE WHEN e.run_no = 0 THEN '' WHEN e.run_no < 0 THEN (SELECT run_id FROM event_run_ids WHERE seq = e.seq)
	ELSE (SELECT id FROM runs WHERE task_id = e.task_id AND number = e.run_no) END`

// typeName and projectName read the dictionary names of the event row e in SQL, for aggregate reads.
const (
	typeName    = `(SELECT name FROM event_types WHERE id = e.type_id)`
	projectName = `(SELECT name FROM projects WHERE id = e.project_id)`
)

// eventColumns are the columns of the event row e, in scanEvent's order; eventNames maps the ids to names and runs.
const eventColumns = `e.seq, e.type_id, e.project_id, e.task_id, e.run_no,
	CASE WHEN e.run_no < 0 THEN (SELECT run_id FROM event_run_ids WHERE seq = e.seq) END,
	e.at, e.detail, e.from_state, e.to_state, e.actor, e.attrs`

// typeID and projectID turn a name parameter into its dictionary id; an unknown name is NULL and matches no row.
const (
	typeID    = `(SELECT id FROM event_types WHERE name = ?)`
	projectID = `(SELECT id FROM projects WHERE name = ?)`
)

// errUnknownID is a dictionary id on an event row that its dictionary does not hold; reads wrap it in ErrCorrupt.
var errUnknownID = errors.New("unknown dictionary id")

// dictID returns the id of name in the dictionary table, adding it on first use.
func dictID(ctx context.Context, q querier, table, name string) (int64, error) {
	var id int64
	err := q.QueryRowContext(ctx, `SELECT id FROM `+table+` WHERE name = ?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = q.QueryRowContext(ctx, `INSERT INTO `+table+` (name) VALUES (?) RETURNING id`, name).Scan(&id)
	}
	if err != nil {
		return 0, fmt.Errorf("store: the %s id of %q: %w", table, name, err)
	}
	return id, nil
}

// eventRow is the stored form of an event's type, project and run.
type eventRow struct {
	typeID, projectID, runNo int64
}

// rowOf maps ev's type, project and run onto the ids it is stored with.
func (t *Tx) rowOf(ctx context.Context, ev model.Event) (eventRow, error) {
	return eventRowOf(ctx, t.tx, string(ev.Type), ev.Project, ev.TaskID, ev.RunID)
}

// eventRowOf maps an event's type, project and run onto its stored ids, adding dictionary names on first use.
func eventRowOf(ctx context.Context, q querier, typ, project string, task model.TaskID, run model.RunID) (eventRow, error) {
	var r eventRow
	var err error
	if r.typeID, err = dictID(ctx, q, typeDict, typ); err != nil {
		return r, err
	}
	if r.projectID, err = dictID(ctx, q, projectDict, project); err != nil {
		return r, err
	}
	if run == "" {
		return r, nil
	}
	err = q.QueryRowContext(ctx, `SELECT number FROM runs WHERE id = ? AND task_id = ?`, string(run),
		string(task)).Scan(&r.runNo)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.runNo <= runNoNone {
		r.runNo = runNoOther
		return r, nil
	}
	if err != nil {
		return r, fmt.Errorf("store: the run number of %q: %w", run, err)
	}
	return r, nil
}

// insertEvent writes ev as row r, once per run and kind for a late_result, and keeps its project's newest event; it
// returns the event's seq.
func (t *Tx) insertEvent(ctx context.Context, ev model.Event, r eventRow, attrs string) (int64, error) {
	if err := t.checkLateOnce(ctx, ev, r); err != nil {
		return 0, err
	}
	var seq int64
	if err := t.tx.QueryRowContext(ctx, `INSERT INTO events (type_id, project_id, task_id, run_no, at, detail,
		from_state, to_state, actor, attrs) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING seq`, r.typeID, r.projectID,
		string(ev.TaskID), r.runNo, toDB(ev.At), storedDetail(ev), string(ev.From), string(ev.To),
		model.CapField(ev.Actor), attrs).Scan(&seq); err != nil {
		return 0, fmt.Errorf("store: append event %q of task %q: %w", ev.Type, ev.TaskID, err)
	}
	if r.runNo == runNoOther {
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO event_run_ids (seq, run_id) VALUES (?, ?)`, seq,
			string(ev.RunID)); err != nil {
			return 0, fmt.Errorf("store: keep run %q of event %d: %w", ev.RunID, seq, err)
		}
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO project_latest (project_id, seq) VALUES (?, ?)
		ON CONFLICT (project_id) DO UPDATE SET seq = excluded.seq`, r.projectID, seq); err != nil {
		return 0, fmt.Errorf("store: note the newest event of project %q: %w", ev.Project, err)
	}
	return seq, nil
}

// checkLateOnce refuses a second late_result of a run and kind with ErrLateRecorded (SCENARIOS WD-20).
func (t *Tx) checkLateOnce(ctx context.Context, ev model.Event, r eventRow) error {
	if ev.Type != model.EventLateResult {
		return nil
	}
	var seen bool
	if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM events e WHERE e.task_id = ? AND e.type_id = ?
		AND e.detail = ? AND `+runIDExpr+` = ?)`, string(ev.TaskID), r.typeID, storedDetail(ev),
		string(ev.RunID)).Scan(&seen); err != nil {
		return fmt.Errorf("store: read the late results of run %q: %w", ev.RunID, err)
	}
	if seen {
		return fmt.Errorf("%w: run %q kind %q", ErrLateRecorded, ev.RunID, ev.Detail)
	}
	return nil
}

// afterEventsDeleted points each project_latest row whose event is gone at the project's newest event left, or
// drops it when none is left, and drops the kept run ids of deleted events.
func afterEventsDeleted(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `UPDATE project_latest SET seq = COALESCE(
		(SELECT MAX(seq) FROM events WHERE project_id = project_latest.project_id), 0)
		WHERE seq NOT IN (SELECT seq FROM events)`); err != nil {
		return fmt.Errorf("store: repair the newest event per project: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM project_latest WHERE seq = 0`); err != nil {
		return fmt.Errorf("store: drop the newest event of projects without events: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM event_run_ids WHERE seq NOT IN (SELECT seq FROM events)`); err != nil {
		return fmt.Errorf("store: drop the run ids of deleted events: %w", err)
	}
	return nil
}

// eventNames caches the dictionaries' id to name maps of one database. Ids never change once committed; a read in a
// Transition never fills it, since a rolled back dictionary row frees its id for another name.
type eventNames struct {
	mu      sync.RWMutex
	byTable map[string]map[int64]string
	// runs maps a task's run numbers to run ids, filled per task.
	runs map[model.TaskID]map[int64]string
}

func newEventNames() *eventNames {
	return &eventNames{byTable: map[string]map[int64]string{}, runs: map[model.TaskID]map[int64]string{}}
}

// runID returns the id of run number no of task; ok is false when the task has no such run. On a miss it reloads
// the task's runs through q, and keeps them when fill is set.
func (n *eventNames) runID(ctx context.Context, q querier, fill bool, task model.TaskID, no int64) (string, bool, error) {
	n.mu.RLock()
	id, ok := n.runs[task][no]
	n.mu.RUnlock()
	if ok {
		return id, true, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT number, id FROM runs WHERE task_id = ?`, string(task))
	if err != nil {
		return "", false, fmt.Errorf("store: read the run ids of task %q: %w", task, err)
	}
	type entry struct {
		no int64
		id string
	}
	all, err := scanAll(rows, func(sc scanner) (entry, error) {
		var e entry
		return e, sc.Scan(&e.no, &e.id)
	})
	if err != nil {
		return "", false, fmt.Errorf("store: read the run ids of task %q: %w", task, err)
	}
	m := make(map[int64]string, len(all))
	for _, e := range all {
		m[e.no] = e.id
	}
	if fill {
		n.mu.Lock()
		n.runs[task] = m
		n.mu.Unlock()
	}
	id, ok = m[no]
	return id, ok, nil
}

// name returns the name of id in table; ok is false when the dictionary holds no such id. On a miss it reloads the
// table through q when fill is set, and reads the one row otherwise.
func (n *eventNames) name(ctx context.Context, q querier, fill bool, table string, id int64) (string, bool, error) {
	n.mu.RLock()
	name, ok := n.byTable[table][id]
	n.mu.RUnlock()
	if ok {
		return name, true, nil
	}
	if !fill {
		err := q.QueryRowContext(ctx, `SELECT name FROM `+table+` WHERE id = ?`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("store: read %s id %d: %w", table, id, err)
		}
		return name, true, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT id, name FROM `+table)
	if err != nil {
		return "", false, fmt.Errorf("store: read the %s dictionary: %w", table, err)
	}
	type entry struct {
		id   int64
		name string
	}
	all, err := scanAll(rows, func(sc scanner) (entry, error) {
		var e entry
		return e, sc.Scan(&e.id, &e.name)
	})
	if err != nil {
		return "", false, fmt.Errorf("store: read the %s dictionary: %w", table, err)
	}
	m := make(map[int64]string, len(all))
	for _, e := range all {
		m[e.id] = e.name
	}
	n.mu.Lock()
	n.byTable[table] = m
	n.mu.Unlock()
	name, ok = m[id]
	return name, ok, nil
}

// eventQuerier reads events through q and maps their ids with names; fill is unset inside a Transition.
type eventQuerier struct {
	querier
	names *eventNames
	fill  bool
}

// evq reads events through the store's connection.
func (s *Store) evq() eventQuerier { return s.evqOn(s.db) }

// evqOn reads events through q, a connection or transaction that appends no event.
func (s *Store) evqOn(q querier) eventQuerier {
	return eventQuerier{querier: q, names: s.names, fill: true}
}

// evq reads events inside the transaction.
func (t *Tx) evq() eventQuerier { return eventQuerier{querier: t.tx, names: t.names, fill: false} }

// all scans rows of eventColumns into events.
func (q eventQuerier) all(ctx context.Context, rows *sql.Rows) ([]model.Event, error) {
	raws, err := scanAll(rows, scanEvent)
	if err != nil {
		return nil, err
	}
	out := make([]model.Event, 0, len(raws))
	for _, r := range raws {
		ev, err := q.resolve(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

// one scans a row of eventColumns; no row is sql.ErrNoRows.
func (q eventQuerier) one(ctx context.Context, row *sql.Row) (model.Event, error) {
	r, err := scanEvent(row)
	if err != nil {
		return model.Event{}, err
	}
	return q.resolve(ctx, r)
}

// resolve names the type and project of r and parses its typed fields; an id no dictionary holds is ErrCorrupt.
func (q eventQuerier) resolve(ctx context.Context, r eventScan) (model.Event, error) {
	ev := r.ev
	seq := fmt.Sprint(ev.Seq)
	typ, ok, err := q.names.name(ctx, q.querier, q.fill, typeDict, r.typeID)
	if err != nil {
		return model.Event{}, err
	}
	if !ok {
		return model.Event{}, corrupt("event", seq, fmt.Errorf("%w: type id %d", errUnknownID, r.typeID))
	}
	if ev.Project, ok, err = q.names.name(ctx, q.querier, q.fill, projectDict, r.projectID); err != nil {
		return model.Event{}, err
	}
	if !ok {
		return model.Event{}, corrupt("event", seq, fmt.Errorf("%w: project id %d", errUnknownID, r.projectID))
	}
	switch {
	case r.runNo > runNoNone:
		run, ok, err := q.names.runID(ctx, q.querier, q.fill, ev.TaskID, r.runNo)
		if err != nil {
			return model.Event{}, err
		}
		if !ok {
			return model.Event{}, corrupt("event", seq, fmt.Errorf("%w: run number %d", errUnknownID, r.runNo))
		}
		ev.RunID = model.RunID(run)
	case r.runNo < runNoNone:
		if !r.kept.Valid {
			return model.Event{}, corrupt("event", seq, fmt.Errorf("%w: no kept run id", errUnknownID))
		}
		ev.RunID = model.RunID(r.kept.String)
	}
	if ev.Type, err = model.ParseEventType(typ); err != nil {
		return model.Event{}, corrupt("event", seq, err)
	}
	if ev.Attrs, err = model.ParseAttrs(ev.Type, r.attrs); err != nil {
		return model.Event{}, corrupt("event", seq, err)
	}
	for _, st := range []struct {
		raw string
		dst *model.TaskState
	}{{r.from, &ev.From}, {r.to, &ev.To}} {
		if st.raw == "" {
			continue
		}
		if *st.dst, err = model.ParseTaskState(st.raw); err != nil {
			return model.Event{}, corrupt("event", seq, err)
		}
	}
	return ev, nil
}

// eventScan is one row of eventColumns before its ids are named.
type eventScan struct {
	ev                model.Event
	typeID, projectID int64
	runNo             int64
	kept              sql.NullString
	from, to, attrs   string
}

func scanEvent(sc scanner) (eventScan, error) {
	var (
		r    eventScan
		task string
		at   int64
	)
	if err := sc.Scan(&r.ev.Seq, &r.typeID, &r.projectID, &task, &r.runNo, &r.kept, &at, &r.ev.Detail, &r.from, &r.to,
		&r.ev.Actor, &r.attrs); err != nil {
		return eventScan{}, err
	}
	r.ev.TaskID, r.ev.At = model.TaskID(task), fromDB(at)
	return r, nil
}
