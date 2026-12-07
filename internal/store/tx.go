package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Tx is one state change in progress. Every write appends its event; all of it commits together or not at all.
type Tx struct {
	tx  *sql.Tx
	now time.Time
	// actor is the context actor of the transition, stamped on each event that names none.
	actor string
	// cost is the alias and price table at the start of the transition.
	cost model.CostTable
	// written lists the event types appended, for the write hook's op.
	written []string
	// quiet marks a Quiet transaction: it signals no change and appends no event.
	quiet bool
}

// Now is the time the transaction stamps on its rows and events.
func (t *Tx) Now() time.Time { return t.now }

// Transition runs fn in one transaction. It commits when fn returns nil and rolls back every row and event
// otherwise. fn reads and writes only through tx: a Store method called inside fn blocks on the one connection.
func (s *Store) Transition(ctx context.Context, fn func(ctx context.Context, tx *Tx) error) error {
	var t *Tx
	err := s.inTx(ctx, func() string { return t.op() }, func(tx *sql.Tx) error {
		t = &Tx{tx: tx, now: s.clock.Now(), actor: model.ActorFrom(ctx), cost: s.costTable()}
		return fn(ctx, t)
	})
	if err == nil {
		s.signalChanged()
	}
	return err
}

// Changed returns a channel that is closed after the next committed Transition. Take it before reading, then
// wait on it, so a commit in between is never missed.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

func (s *Store) signalChanged() {
	s.mu.Lock()
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

// AppendEvent appends ev, stamped with the transaction time when At is zero, and returns its sequence number.
func (t *Tx) AppendEvent(ctx context.Context, ev model.Event) (int64, error) {
	if t.quiet {
		return 0, fmt.Errorf("%w: event %q in a quiet transaction; append it through Transition", ErrInvalid, ev.Type)
	}
	if _, err := model.ParseEventType(string(ev.Type)); err != nil {
		return 0, fmt.Errorf("%w: event: %w", ErrInvalid, err)
	}
	if ev.Project == "" && !ev.Type.Daemon() {
		return 0, fmt.Errorf("%w: event %q has no project; set Event.Project", ErrInvalid, ev.Type)
	}
	if err := checkEvent(ev); err != nil {
		return 0, err
	}
	if ev.At.IsZero() {
		ev.At = t.now
	}
	if ev.Actor == "" {
		ev.Actor = t.actor
	}
	attrs, err := ev.Attrs.Encode(ev.Type)
	if err != nil {
		return 0, fmt.Errorf("%w: event of task %q: %w", ErrInvalid, ev.TaskID, err)
	}
	res, err := t.tx.ExecContext(ctx, `INSERT INTO events (type, project, task_id, run_id, at, detail, from_state,
		to_state, actor, attrs) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, string(ev.Type), ev.Project, string(ev.TaskID),
		string(ev.RunID), toDB(ev.At), storedDetail(ev), string(ev.From), string(ev.To), model.CapField(ev.Actor), attrs)
	if err != nil {
		return 0, appendError(ev, err)
	}
	t.written = append(t.written, string(ev.Type))
	seq, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: append event %q of task %q: %w", ev.Type, ev.TaskID, err)
	}
	return seq, nil
}

// CreateTask inserts task (state queued when empty) and appends task_created.
func (t *Tx) CreateTask(ctx context.Context, task model.Task) error {
	if task.ID == "" || task.Project == "" {
		return fmt.Errorf("%w: task %q of project %q; set Task.ID and Task.Project", ErrInvalid, task.ID, task.Project)
	}
	if task.FixLane && !task.OwnerTask {
		return fmt.Errorf("%w: task %q is a fix lane task without OwnerTask; set Task.OwnerTask so it spawns its own prompt", ErrInvalid, task.ID)
	}
	if task.State == "" {
		task.State = model.TaskQueued
	}
	if err := checkTaskEnums(task); err != nil {
		return fmt.Errorf("%w: task %q: %w", ErrInvalid, task.ID, err)
	}
	task.Priority = cmp.Or(task.Priority, model.PriorityNormal)
	if _, err := model.ParsePriority(string(task.Priority)); err != nil {
		return fmt.Errorf("%w: task %q: %w", ErrInvalid, task.ID, err)
	}
	after, err := json.Marshal(nonNil(task.After))
	if err != nil {
		return fmt.Errorf("store: encode after of task %q: %w", task.ID, err)
	}
	allowed, err := json.Marshal(nonNil(task.AllowedPaths))
	if err != nil {
		return fmt.Errorf("store: encode allowed paths of task %q: %w", task.ID, err)
	}
	labels, err := json.Marshal(nonNil(task.Labels))
	if err != nil {
		return fmt.Errorf("store: encode labels of task %q: %w", task.ID, err)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO tasks (id, project, title, prompt, shape, state, owner_task,
		after_ids, owner_model, project_model, picked_model, created_at, updated_at, worker_kind,
		allowed_paths, branch, pr, priority, labels, upgrade, chosen_model, model_rule, fix_lane,
		superseded_by, fix_lane_seq, milestone, size) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CASE WHEN ? THEN (SELECT COALESCE(MAX(fix_lane_seq), 0) + 1 FROM tasks) ELSE 0 END, ?, ?)`,
		string(task.ID), task.Project, task.Title, task.Prompt, string(task.Shape), string(task.State),
		boolToDB(task.OwnerTask), string(after), task.OwnerModel, task.ProjectModel, task.PickedModel,
		toDB(t.now), toDB(t.now), task.WorkerKind, string(allowed), task.Branch, task.PR,
		string(task.Priority), string(labels), boolToDB(task.Upgrade), task.ChosenModel, task.ModelRule, boolToDB(task.FixLane),
		string(task.SupersededBy), boolToDB(task.FixLane), string(task.Milestone), string(task.Size)); err != nil {
		return fmt.Errorf("store: create task %q: %w", task.ID, err)
	}
	_, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventTaskCreated, Project: task.Project, TaskID: task.ID, Detail: task.Title,
	})
	return err
}

// SetTaskState moves a task to state to, if the model allows it, and appends task_state with both states and
// detail.
func (t *Tx) SetTaskState(ctx context.Context, id model.TaskID, to model.TaskState, detail string) error {
	return t.SetTaskStateRetryable(ctx, id, to, detail, false)
}

// SetTaskStateAt is SetTaskState at revision rev; a task written since is a *StaleRevisionError (OA-10).
func (t *Tx) SetTaskStateAt(ctx context.Context, id model.TaskID, rev int64, to model.TaskState, detail string) error {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	return t.setTaskState(ctx, task, rev, to, detail, nil)
}

func (t *Tx) setTaskState(ctx context.Context, task model.Task, rev int64, to model.TaskState, detail string,
	attrs model.Attrs) error {
	id := task.ID
	if task.Revision != rev {
		return &StaleRevisionError{Task: id, Expected: rev, Actual: task.Revision}
	}
	if err := task.State.CanTransition(to); err != nil {
		return fmt.Errorf("store: task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET state = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, string(to), toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set state of task %q: %w", id, err)
	}
	if to == model.TaskDone || to == model.TaskCanceled {
		if err := t.endOpenRuns(ctx, id, to); err != nil {
			return err
		}
	}
	if detail == "" {
		detail = fmt.Sprintf("%s -> %s", task.State, to)
	}
	_, err := t.AppendEvent(ctx, model.Event{
		Type: model.EventTaskState, Project: task.Project, TaskID: id, Detail: detail, From: task.State, To: to,
		Attrs: attrs,
	})
	return err
}

// Task reads one task inside the transaction.
func (t *Tx) Task(ctx context.Context, id model.TaskID) (model.Task, error) {
	return readTask(ctx, t.tx, id)
}

// ProjectTasks reads the tasks of project inside the transaction, oldest first.
func (t *Tx) ProjectTasks(ctx context.Context, project string) ([]model.Task, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE project = ?
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read tasks of project %q: %w", project, err)
	}
	return scanAll(rows, scanTask)
}

// LastTaskEvent reads the newest event of type typ of task id inside the transaction; none is ErrNotFound.
func (t *Tx) LastTaskEvent(ctx context.Context, id model.TaskID, typ model.EventType) (model.Event, error) {
	ev, err := scanEvent(t.tx.QueryRowContext(ctx, `SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor,
		attrs FROM events WHERE task_id = ? AND type = ? ORDER BY seq DESC LIMIT 1`, string(id), string(typ)))
	if err != nil {
		return model.Event{}, notFound(err, "event "+string(typ)+" of task", string(id))
	}
	return ev, nil
}

// CreateRun inserts run (state starting when empty, started now) with its worker and appends run_started.
func (t *Tx) CreateRun(ctx context.Context, run model.Run) error {
	if run.ID == "" || run.TaskID == "" || run.Number < 1 {
		return fmt.Errorf("%w: run %q of task %q number %d; set Run.ID, Run.TaskID and a Number from 1",
			ErrInvalid, run.ID, run.TaskID, run.Number)
	}
	if run.State == "" {
		run.State = model.RunStarting
	}
	if _, err := model.ParseRunState(string(run.State)); err != nil {
		return fmt.Errorf("%w: run %q: %w", ErrInvalid, run.ID, err)
	}
	task, err := readTask(ctx, t.tx, run.TaskID)
	if err != nil {
		return err
	}
	if err := t.requireNoLiveRun(ctx, run); err != nil {
		return err
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = t.now
	}
	b, w := run.Budget, run.Worker
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO runs (id, task_id, number, slot, branch, token, fix_rounds,
		review_nudges, stalls, input_tokens, output_tokens, total_tokens, state, result, started_at, ended_at,
		host, agent, workspace, tab, pane, context_pct, footer_waits, continue_nudges, secure_nudges, hint, tail,
		seen_input, seen_output, runtime, billable_tokens, compactions, compacting)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(run.ID), string(run.TaskID), run.Number, run.Slot, run.Branch, string(run.Token), b.FixRounds,
		b.ReviewNudges, b.Stalls, b.InputTokens, b.OutputTokens, b.TotalTokens, string(run.State),
		toDB(run.StartedAt), w.Host, w.Agent, w.Workspace, w.Tab, w.Pane, b.ContextPct, b.FooterWaits,
		b.ContinueNudges, b.SecureNudges, run.Hint, run.Tail, b.SeenInput, b.SeenOutput, w.Runtime, b.BillableTokens,
		b.Compactions, b.Compacting); err != nil {
		return fmt.Errorf("store: create run %q of task %q: %w", run.ID, run.TaskID, err)
	}
	_, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventRunStarted, Project: task.Project, TaskID: run.TaskID, RunID: run.ID,
		Detail: fmt.Sprintf("run %d", run.Number),
	})
	return err
}

// requireNoLiveRun refuses run while another live run holds its slot (slot 0 is no slot).
func (t *Tx) requireNoLiveRun(ctx context.Context, run model.Run) error {
	if run.Slot < 1 {
		return nil
	}
	rows, err := t.tx.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE slot = ? AND id != ?`, run.Slot,
		string(run.ID))
	if err != nil {
		return fmt.Errorf("store: read the runs of slot %d before run %q: %w", run.Slot, run.ID, err)
	}
	others, err := scanAll(rows, scanRun)
	if err != nil {
		return err
	}
	for _, o := range others {
		if !o.State.Terminal() {
			return fmt.Errorf("%w: run %q (%s) of task %q holds slot %d, so run %q of task %q cannot start; end it first",
				ErrRunLive, o.ID, o.State, o.TaskID, o.Slot, run.ID, run.TaskID)
		}
	}
	return nil
}

// SetRunState moves a run to state to, if the model allows it, and appends run_state; a terminal state ends it.
func (t *Tx) SetRunState(ctx context.Context, id model.RunID, to model.RunState, detail string) error {
	return t.SetRunStateAttrs(ctx, id, to, detail, nil)
}

// SetRunStateAttrs is SetRunState whose run_state event carries attrs, such as the reason of a stall or rollover.
func (t *Tx) SetRunStateAttrs(ctx context.Context, id model.RunID, to model.RunState, detail string,
	attrs model.Attrs) error {
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	if err := run.State.CanTransition(to); err != nil {
		return fmt.Errorf("store: run %q: %w", id, err)
	}
	var ended int64
	if to.Terminal() {
		ended = toDB(t.now)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE runs SET state = ?, ended_at = ? WHERE id = ?`,
		string(to), ended, string(id)); err != nil {
		return fmt.Errorf("store: set state of run %q: %w", id, err)
	}
	if to.Terminal() {
		if err := t.closeRunToolQuestions(ctx, id, to); err != nil {
			return err
		}
	}
	if detail == "" {
		detail = fmt.Sprintf("%s -> %s", run.State, to)
	}
	attrs = attrs.With(model.AttrRunState, string(to))
	_, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventRunState, Project: project, TaskID: run.TaskID, RunID: id, Detail: detail, Attrs: attrs,
	})
	return err
}

// SetRunWorker stores where the run's agent lives once its start succeeded; it appends no event.
func (t *Tx) SetRunWorker(ctx context.Context, id model.RunID, w model.Worker) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE runs SET host = ?, agent = ?, workspace = ?, tab = ?, pane = ?,
		runtime = ? WHERE id = ?`, w.Host, w.Agent, w.Workspace, w.Tab, w.Pane, w.Runtime, string(id))
	if err != nil {
		return fmt.Errorf("store: set worker of run %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return fmt.Errorf("store: set worker of run %q: %w", id, err)
		}
		return fmt.Errorf("%w: run %q", ErrNotFound, id)
	}
	return nil
}

// Run reads one run inside the transaction; a missing one is ErrNotFound.
func (t *Tx) Run(ctx context.Context, id model.RunID) (model.Run, error) {
	return readRun(ctx, t.tx, id)
}

// Runs returns the runs of a task by number inside the transaction.
func (t *Tx) Runs(ctx context.Context, task model.TaskID) ([]model.Run, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY number`,
		string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read runs of task %q: %w", task, err)
	}
	return scanAll(rows, scanRun)
}

// LatestRun reads the task's run with the highest number; a task without runs is ErrNotFound.
func (t *Tx) LatestRun(ctx context.Context, task model.TaskID) (model.Run, error) {
	r, err := scanRun(t.tx.QueryRowContext(ctx,
		`SELECT `+runColumns+` FROM runs WHERE task_id = ? ORDER BY number DESC LIMIT 1`, string(task)))
	if err != nil {
		return model.Run{}, notFound(err, "latest run of task", string(task))
	}
	return r, nil
}

// SetRunBudget stores what the run has spent so far as the run's running total and queues a budget check for the
// scheduler; it appends no event (SCENARIOS UI-R09).
func (t *Tx) SetRunBudget(ctx context.Context, id model.RunID, b model.Budget) error {
	run, project, err := t.runWithProject(ctx, id)
	if err != nil {
		return err
	}
	if err := t.writeBudget(ctx, id, b); err != nil {
		return err
	}
	return t.queueBudgetCheck(ctx, id, project, run.TaskID)
}

// SetRunCounts stores the run's ladder counts (fix rounds, nudges, stalls, footer waits, compactions) and appends no
// event; the token and context columns stay as SetRunBudget last wrote them.
func (t *Tx) SetRunCounts(ctx context.Context, id model.RunID, b model.Budget) error {
	return t.setRun(ctx, id, "counts", `UPDATE runs SET fix_rounds = ?, review_nudges = ?, stalls = ?,
		footer_waits = ?, continue_nudges = ?, secure_nudges = ?, compactions = ?, compacting = ? WHERE id = ?`,
		b.FixRounds, b.ReviewNudges, b.Stalls, b.FooterWaits, b.ContinueNudges, b.SecureNudges, b.Compactions,
		b.Compacting, string(id))
}

func (t *Tx) writeBudget(ctx context.Context, id model.RunID, b model.Budget) error {
	return t.setRun(ctx, id, "budget", `UPDATE runs SET fix_rounds = ?, review_nudges = ?, stalls = ?,
		input_tokens = ?, output_tokens = ?, total_tokens = ?, context_pct = ?, footer_waits = ?, continue_nudges = ?,
		secure_nudges = ?, seen_input = ?, seen_output = ?, billable_tokens = ?, compactions = ?, compacting = ?
		WHERE id = ?`, b.FixRounds, b.ReviewNudges, b.Stalls, b.InputTokens, b.OutputTokens, b.TotalTokens,
		b.ContextPct, b.FooterWaits, b.ContinueNudges, b.SecureNudges, b.SeenInput, b.SeenOutput, b.BillableTokens,
		b.Compactions, b.Compacting, string(id))
}

// setRun runs one UPDATE of a run row; a missing run is ErrNotFound.
func (t *Tx) setRun(ctx context.Context, id model.RunID, what, query string, args ...any) error {
	res, err := t.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: set %s of run %q: %w", what, id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: set %s of run %q: %w", what, id, err)
	}
	if n == 0 {
		return fmt.Errorf("%w: run %q", ErrNotFound, id)
	}
	return nil
}

func (t *Tx) runWithProject(ctx context.Context, id model.RunID) (model.Run, string, error) {
	run, err := readRun(ctx, t.tx, id)
	if err != nil {
		return model.Run{}, "", err
	}
	task, err := readTask(ctx, t.tx, run.TaskID)
	if err != nil {
		return model.Run{}, "", err
	}
	return run, task.Project, nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
