package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const taskColumns = `id, project, title, prompt, shape, state, owner_task, after_ids, owner_model, project_model,
	picked_model, created_at, updated_at, worker_kind, allowed_paths, revision, branch, pr, priority,
	labels, upgrade, chosen_model, model_rule, fix_lane, superseded_by, fix_lane_seq, milestone, size, duplicate_of, rank,
	COALESCE(NULLIF(state_since, 0), created_at), intake_warnings`

// runColumns reads a run; a run flagged hint_is_prompt reads the task's prompt (SCENARIOS SQ-40), NULL when the task row is gone.
const runColumns = `id, task_id, number, slot, branch, token, fix_rounds, review_nudges, stalls, input_tokens,
	output_tokens, total_tokens, state, result, started_at, ended_at, host, agent, workspace, tab, pane, context_pct,
	footer_waits, continue_nudges, secure_nudges,
	CASE WHEN hint_is_prompt = 1 THEN (SELECT prompt FROM tasks WHERE tasks.id = runs.task_id) ELSE hint END, seen_input, seen_output, runtime,
	billable_tokens, compactions, compacting, effort`

type scanner interface{ Scan(dest ...any) error }

func scanTask(sc scanner) (model.Task, error) {
	var (
		t                       model.Task
		id, shape, state, after string
		supersededBy            string
		milestone, size         string
		duplicateOf             string
		allowed, priority       string
		labels                  string
		ownerTask, created, upd int64
		upgrade, fixLane        int64
		stateSince              int64
		warnings                string
	)
	if err := sc.Scan(&id, &t.Project, &t.Title, &t.Prompt, &shape, &state, &ownerTask, &after, &t.OwnerModel,
		&t.ProjectModel, &t.PickedModel, &created, &upd, &t.WorkerKind,
		&allowed, &t.Revision, &t.Branch, &t.PR, &priority,
		&labels, &upgrade, &t.ChosenModel, &t.ModelRule, &fixLane, &supersededBy, &t.FixLaneSeq, &milestone, &size, &duplicateOf, &t.Rank, &stateSince, &warnings); err != nil {
		return model.Task{}, err
	}
	t.ID, t.SupersededBy = model.TaskID(id), model.TaskID(supersededBy)
	t.DuplicateOf = model.TaskID(duplicateOf)
	var err error
	if t.Shape, err = model.ParseShape(shape); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if t.State, err = model.ParseTaskState(state); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if t.Priority, err = model.ParsePriority(priority); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if err := json.Unmarshal([]byte(after), &t.After); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if len(t.After) == 0 {
		t.After = nil
	}
	if err := json.Unmarshal([]byte(allowed), &t.AllowedPaths); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if len(t.AllowedPaths) == 0 {
		t.AllowedPaths = nil
	}
	if err := json.Unmarshal([]byte(labels), &t.Labels); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if len(t.Labels) == 0 {
		t.Labels = nil
	}
	if size != "" {
		if t.Size, err = model.ParseSize(size); err != nil {
			return model.Task{}, corrupt("task", id, err)
		}
	}
	t.Milestone = model.MilestoneID(milestone)
	if err := json.Unmarshal([]byte(warnings), &t.Warnings); err != nil {
		return model.Task{}, corrupt("task", id, err)
	}
	if len(t.Warnings) == 0 {
		t.Warnings = nil
	}
	t.Upgrade = upgrade != 0
	t.FixLane = fixLane != 0
	t.OwnerTask = ownerTask != 0
	t.CreatedAt, t.UpdatedAt, t.StateSince = fromDB(created), fromDB(upd), fromDB(stateSince)
	return t, nil
}

func scanRun(sc scanner) (model.Run, error) {
	var (
		r                           model.Run
		id, task, token, state, res string
		started, ended              int64
		hint                        sql.NullString
	)
	b := &r.Budget
	if err := sc.Scan(&id, &task, &r.Number, &r.Slot, &r.Branch, &token, &b.FixRounds, &b.ReviewNudges, &b.Stalls,
		&b.InputTokens, &b.OutputTokens, &b.TotalTokens, &state, &res, &started, &ended, &r.Worker.Host, &r.Worker.Agent,
		&r.Worker.Workspace, &r.Worker.Tab, &r.Worker.Pane, &b.ContextPct, &b.FooterWaits, &b.ContinueNudges,
		&b.SecureNudges, &hint, &b.SeenInput, &b.SeenOutput, &r.Worker.Runtime,
		&b.BillableTokens, &b.Compactions, &b.Compacting, &b.Effort); err != nil {
		return model.Run{}, err
	}
	r.ID, r.TaskID, r.Token = model.RunID(id), model.TaskID(task), model.Token(token)
	if !hint.Valid {
		return model.Run{}, corrupt("run", id, fmt.Errorf("task %q is missing, so the run has no hint; restore the task row", task))
	}
	r.Hint = hint.String
	var err error
	if r.State, err = model.ParseRunState(state); err != nil {
		return model.Run{}, corrupt("run", id, err)
	}
	if res != "" {
		r.Result = &model.Result{}
		if err := json.Unmarshal([]byte(res), r.Result); err != nil {
			return model.Run{}, corrupt("run", id, err)
		}
	}
	r.StartedAt, r.EndedAt = fromDB(started), fromDB(ended)
	return r, nil
}

func scanEvent(sc scanner) (model.Event, error) {
	var (
		ev             model.Event
		typ, task, run string
		at             int64
	)
	var from, to, attrs string
	if err := sc.Scan(&ev.Seq, &typ, &ev.Project, &task, &run, &at, &ev.Detail, &from, &to, &ev.Actor, &attrs); err != nil {
		return model.Event{}, err
	}
	var err error
	if ev.Type, err = model.ParseEventType(typ); err != nil {
		return model.Event{}, corrupt("event", fmt.Sprint(ev.Seq), err)
	}
	if ev.Attrs, err = model.ParseAttrs(ev.Type, attrs); err != nil {
		return model.Event{}, corrupt("event", fmt.Sprint(ev.Seq), err)
	}
	for _, st := range []struct {
		raw string
		dst *model.TaskState
	}{{from, &ev.From}, {to, &ev.To}} {
		if st.raw == "" {
			continue
		}
		if *st.dst, err = model.ParseTaskState(st.raw); err != nil {
			return model.Event{}, corrupt("event", fmt.Sprint(ev.Seq), err)
		}
	}
	ev.TaskID, ev.RunID, ev.At = model.TaskID(task), model.RunID(run), fromDB(at)
	return ev, nil
}

func readTask(ctx context.Context, q querier, id model.TaskID) (model.Task, error) {
	t, err := scanTask(q.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id = ?`, string(id)))
	if err != nil {
		return model.Task{}, notFound(err, "task", string(id))
	}
	return t, nil
}

func readRun(ctx context.Context, q querier, id model.RunID) (model.Run, error) {
	r, err := scanRun(q.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, string(id)))
	if err != nil {
		return model.Run{}, notFound(err, "run", string(id))
	}
	return r, nil
}

// Task reads one task; a missing one is ErrNotFound.
func (s *Store) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	t, err := scanTaskLane(s.db.QueryRowContext(ctx, `SELECT `+laneColumns+` FROM tasks WHERE id = ?`, string(id)))
	if err != nil {
		return model.Task{}, notFound(err, "task", string(id))
	}
	return t, nil
}

// laneColumns are taskColumns plus the lane, which list reads of the current schema add; readTask leaves it out, so
// a store at an older schema still reads tasks in a transition (SCENARIOS CH-64).
const laneColumns = taskColumns + `, lane`

// scanTaskLane scans a row of laneColumns.
func scanTaskLane(sc scanner) (model.Task, error) {
	var lane string
	t, err := scanTask(laneScanner{sc: sc, lane: &lane})
	t.Lane = lane
	return t, err
}

// laneScanner scans the lane after the task columns.
type laneScanner struct {
	sc   scanner
	lane *string
}

// Scan scans dest, then the lane.
func (l laneScanner) Scan(dest ...any) error { return l.sc.Scan(append(dest, l.lane)...) }

// Run reads one run; a missing one is ErrNotFound.
func (s *Store) Run(ctx context.Context, id model.RunID) (model.Run, error) {
	return readRun(ctx, s.db, id)
}

// Runs returns the runs of a task by number.
func (s *Store) Runs(ctx context.Context, task model.TaskID) ([]model.Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY number`,
		string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read runs of task %q: %w", task, err)
	}
	return scanAll(rows, scanRun)
}

// Events returns the event log of a task in append order.
func (s *Store) Events(ctx context.Context, task model.TaskID) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs FROM events WHERE task_id = ? ORDER BY seq`,
		string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read events of task %q: %w", task, err)
	}
	return scanAll(rows, scanEvent)
}

// TaskEventsAfter returns up to limit events of task with a sequence number above seq, in append order.
func (s *Store) TaskEventsAfter(ctx context.Context, task model.TaskID, seq int64, limit int) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs FROM events WHERE task_id = ? AND seq > ? ORDER BY seq LIMIT ?`,
		string(task), seq, limit)
	if err != nil {
		return nil, fmt.Errorf("store: read events of task %q after %d: %w", task, seq, err)
	}
	return scanAll(rows, scanEvent)
}

// taskMarks is the placeholders and arguments of an IN list over ids.
func taskMarks(ids []model.TaskID) (string, []any) {
	args := make([]any, 0, len(ids))
	for _, id := range ids {
		args = append(args, string(id))
	}
	return strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", "), args
}

// RunsOf returns the runs of every task in ids by number, grouped by task, in one read; a task without runs is absent.
func (s *Store) RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error) {
	out := map[model.TaskID][]model.Run{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id IN (`+marks+`) ORDER BY task_id, number`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read runs of %d tasks: %w", len(ids), err)
	}
	runs, err := scanAll(rows, scanRun)
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		out[r.TaskID] = append(out[r.TaskID], r)
	}
	return out, nil
}

// OpenTasks returns every task that is not in a terminal state, oldest first; a restart resumes these.
func (s *Store) OpenTasks(ctx context.Context) ([]model.Task, error) {
	var terminal []any
	for _, st := range model.AllTaskStates {
		if st.Terminal() {
			terminal = append(terminal, string(st))
		}
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(terminal)), ", ")
	rows, err := s.db.QueryContext(ctx, `SELECT `+laneColumns+` FROM tasks WHERE state NOT IN (`+marks+`)
		ORDER BY created_at, id`, terminal...)
	if err != nil {
		return nil, fmt.Errorf("store: read open tasks: %w", err)
	}
	return scanAll(rows, scanTaskLane)
}

// EventsAfter returns up to limit events with a sequence number above seq, in append order.
func (s *Store) EventsAfter(ctx context.Context, seq int64, limit int) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs FROM events WHERE seq > ? ORDER BY seq LIMIT ?`,
		seq, limit)
	if err != nil {
		return nil, fmt.Errorf("store: read events after %d: %w", seq, err)
	}
	return scanAll(rows, scanEvent)
}

// EventsQuery selects a page of EventsFiltered; an empty Type, Task or Project does not narrow.
type EventsQuery struct {
	After   int64
	Type    model.EventType
	Task    model.TaskID
	Project string
	Limit   int
}

// eventsFilteredSQL builds the query and arguments of q.
func eventsFilteredSQL(q EventsQuery) (string, []any) {
	where, args := []string{"seq > ?"}, []any{q.After}
	if q.Type != "" {
		where, args = append(where, "type = ?"), append(args, string(q.Type))
	}
	if q.Task != "" {
		where, args = append(where, "task_id = ?"), append(args, string(q.Task))
	}
	if q.Project != "" {
		where, args = append(where, "project = ?"), append(args, q.Project)
	}
	return `SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs FROM events WHERE ` +
		strings.Join(where, " AND ") + ` ORDER BY seq LIMIT ?`, append(args, q.Limit)
}

// EventsFiltered returns up to q.Limit events above q.After that match the filters, in append order (SCENARIOS AC-34).
func (s *Store) EventsFiltered(ctx context.Context, q EventsQuery) ([]model.Event, error) {
	text, args := eventsFilteredSQL(q)
	rows, err := s.db.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the event log after %d (type %q, task %q, project %q): %w", q.After, q.Type,
			q.Task, q.Project, err)
	}
	return scanAll(rows, scanEvent)
}

// LastTaskEvent returns the newest event of type typ of task; none is ErrNotFound.
func (s *Store) LastTaskEvent(ctx context.Context, task model.TaskID, typ model.EventType) (model.Event, error) {
	ev, err := scanEvent(s.db.QueryRowContext(ctx, `SELECT seq, type, project, task_id, run_id, at, detail, from_state,
		to_state, actor, attrs FROM events WHERE task_id = ? AND type = ? ORDER BY seq DESC LIMIT 1`, string(task),
		string(typ)))
	if err != nil {
		return model.Event{}, notFound(err, "event "+string(typ)+" of task", string(task))
	}
	return ev, nil
}

// LastProjectEvent returns the newest event of type typ of project; none is ErrNotFound.
func (s *Store) LastProjectEvent(ctx context.Context, project string, typ model.EventType) (model.Event, error) {
	ev, err := scanEvent(s.db.QueryRowContext(ctx, `SELECT seq, type, project, task_id, run_id, at, detail, from_state,
		to_state, actor, attrs FROM events WHERE project = ? AND type = ? ORDER BY seq DESC LIMIT 1`, project, string(typ)))
	if err != nil {
		return model.Event{}, notFound(err, "event "+string(typ)+" of project", project)
	}
	return ev, nil
}

// ProjectEventsAfter returns the events of type typ of project with a sequence number above seq, in append order.
func (s *Store) ProjectEventsAfter(ctx context.Context, project string, typ model.EventType, seq int64) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state,
		actor, attrs FROM events WHERE project = ? AND type = ? AND seq > ? ORDER BY seq`, project, string(typ), seq)
	if err != nil {
		return nil, fmt.Errorf("store: read the %s events of project %s after %d: %w", typ, project, seq, err)
	}
	return scanAll(rows, scanEvent)
}

// LastEventSeq returns the sequence number of the newest event, 0 when the log is empty.
func (s *Store) LastEventSeq(ctx context.Context) (int64, error) {
	var seq int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM events`).Scan(&seq); err != nil {
		return 0, fmt.Errorf("store: read last event seq: %w", err)
	}
	return seq, nil
}

// LastEventAt returns when the project's newest event happened; ok is false when it has none.
func (s *Store) LastEventAt(ctx context.Context, project string) (at time.Time, ok bool, err error) {
	var n sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(at) FROM events WHERE project = ?`, project).Scan(&n); err != nil {
		return time.Time{}, false, fmt.Errorf("store: read the last event time of %s: %w", project, err)
	}
	if !n.Valid {
		return time.Time{}, false, nil
	}
	return fromDB(n.Int64), true, nil
}

// ProjectTasks returns every task of a project, oldest first, whatever its state.
func (s *Store) ProjectTasks(ctx context.Context, project string) ([]model.Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+laneColumns+` FROM tasks WHERE project = ?
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read tasks of project %q: %w", project, err)
	}
	return scanAll(rows, scanTaskLane)
}

// Projects returns the names of every project with a task, sorted.
func (s *Store) Projects(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT project FROM tasks ORDER BY project`)
	if err != nil {
		return nil, fmt.Errorf("store: read projects: %w", err)
	}
	return scanAll(rows, func(sc scanner) (string, error) {
		var p string
		return p, sc.Scan(&p)
	})
}
