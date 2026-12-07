package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const taskColumns = `id, project, title, prompt, shape, state, owner_task, after_ids, owner_model, project_model,
	picked_model, created_at, updated_at, worker_kind, allowed_paths, revision, branch, pr, priority,
	labels, upgrade, chosen_model, model_rule, fix_lane, superseded_by, fix_lane_seq, milestone, size, duplicate_of`

const runColumns = `id, task_id, number, slot, branch, token, fix_rounds, review_nudges, stalls, input_tokens,
	output_tokens, total_tokens, state, result, started_at, ended_at, host, agent, workspace, tab, pane, context_pct,
	footer_waits, continue_nudges, secure_nudges, hint, tail, seen_input, seen_output, runtime,
	billable_tokens, compactions, compacting`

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
	)
	if err := sc.Scan(&id, &t.Project, &t.Title, &t.Prompt, &shape, &state, &ownerTask, &after, &t.OwnerModel,
		&t.ProjectModel, &t.PickedModel, &created, &upd, &t.WorkerKind,
		&allowed, &t.Revision, &t.Branch, &t.PR, &priority,
		&labels, &upgrade, &t.ChosenModel, &t.ModelRule, &fixLane, &supersededBy, &t.FixLaneSeq, &milestone, &size, &duplicateOf); err != nil {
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
	t.Upgrade = upgrade != 0
	t.FixLane = fixLane != 0
	t.OwnerTask = ownerTask != 0
	t.CreatedAt, t.UpdatedAt = fromDB(created), fromDB(upd)
	return t, nil
}

func scanRun(sc scanner) (model.Run, error) {
	var (
		r                           model.Run
		id, task, token, state, res string
		started, ended              int64
	)
	b := &r.Budget
	if err := sc.Scan(&id, &task, &r.Number, &r.Slot, &r.Branch, &token, &b.FixRounds, &b.ReviewNudges, &b.Stalls,
		&b.InputTokens, &b.OutputTokens, &b.TotalTokens, &state, &res, &started, &ended, &r.Worker.Host, &r.Worker.Agent,
		&r.Worker.Workspace, &r.Worker.Tab, &r.Worker.Pane, &b.ContextPct, &b.FooterWaits, &b.ContinueNudges,
		&b.SecureNudges, &r.Hint, &r.Tail, &b.SeenInput, &b.SeenOutput, &r.Worker.Runtime,
		&b.BillableTokens, &b.Compactions, &b.Compacting); err != nil {
		return model.Run{}, err
	}
	r.ID, r.TaskID, r.Token = model.RunID(id), model.TaskID(task), model.Token(token)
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
	return readTask(ctx, s.db, id)
}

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
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE state NOT IN (`+marks+`)
		ORDER BY created_at, id`, terminal...)
	if err != nil {
		return nil, fmt.Errorf("store: read open tasks: %w", err)
	}
	return scanAll(rows, scanTask)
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
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE project = ?
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read tasks of project %q: %w", project, err)
	}
	return scanAll(rows, scanTask)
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

// DoneSince returns the newest limit tasks in state done that finished at or after since, the least recently
// updated first, and how many done tasks that leaves out.
func (s *Store) DoneSince(ctx context.Context, since time.Time, limit int) ([]model.Task, int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE state = ? AND updated_at >= ?
		ORDER BY updated_at DESC, id DESC LIMIT ?`, string(model.TaskDone), toDB(since), limit)
	if err != nil {
		return nil, 0, fmt.Errorf("store: read done tasks since %s: %w", since.Format(time.RFC3339), err)
	}
	tasks, err := scanAll(rows, scanTask)
	if err != nil {
		return nil, 0, err
	}
	slices.Reverse(tasks)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE state = ?`, string(model.TaskDone)).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count done tasks: %w", err)
	}
	return tasks, total - len(tasks), nil
}

// DoneIDsOf returns the tasks of ids that are done, in one read.
func (s *Store) DoneIDsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]bool, error) {
	out := map[model.TaskID]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tasks WHERE state = ? AND id IN (`+marks+`)`,
		append([]any{string(model.TaskDone)}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("store: read which of %d tasks are done: %w", len(ids), err)
	}
	got, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id model.TaskID
		return id, sc.Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	for _, id := range got {
		out[id] = true
	}
	return out, nil
}

// LatestVerdictsOf returns the newest gate_verdict event of each task of ids, in one read; a task without one is absent.
func (s *Store) LatestVerdictsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.Event, error) {
	out := map[model.TaskID]model.Event{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events WHERE seq IN (
		SELECT MAX(seq) FROM events WHERE type = ? AND task_id IN (`+marks+`) GROUP BY task_id)`,
		append([]any{string(model.EventGateVerdict)}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("store: read the gate verdicts of %d tasks: %w", len(ids), err)
	}
	evs, err := scanAll(rows, scanEvent)
	if err != nil {
		return nil, err
	}
	for _, ev := range evs {
		out[ev.TaskID] = ev
	}
	return out, nil
}
