package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrMilestoneOpen is a milestone activation in a project that already has an open milestone (SCENARIOS MS-2).
var ErrMilestoneOpen = errors.New("store: project already has an open milestone")

const milestoneColumns = `id, project, title, goal, state, report, rounds, retro, created_at, updated_at,
	activated_at, closed_at`

func scanMilestone(sc scanner) (model.Milestone, error) {
	var (
		m                 model.Milestone
		id, state         string
		created, upd, act int64
		closed            int64
	)
	if err := sc.Scan(&id, &m.Project, &m.Title, &m.Goal, &state, &m.Report, &m.Rounds, &m.Retro, &created, &upd,
		&act, &closed); err != nil {
		return model.Milestone{}, err
	}
	m.ID = model.MilestoneID(id)
	var err error
	if m.State, err = model.ParseMilestoneState(state); err != nil {
		return model.Milestone{}, corrupt("milestone", id, err)
	}
	m.CreatedAt, m.UpdatedAt, m.ActivatedAt, m.ClosedAt = fromDB(created), fromDB(upd), fromDB(act), fromDB(closed)
	return m, nil
}

func readMilestone(ctx context.Context, q querier, id model.MilestoneID) (model.Milestone, error) {
	m, err := scanMilestone(q.QueryRowContext(ctx, `SELECT `+milestoneColumns+` FROM milestones WHERE id = ?`,
		string(id)))
	if err != nil {
		return model.Milestone{}, notFound(err, "milestone", string(id))
	}
	return m, nil
}

func readMilestones(ctx context.Context, q querier, project string) ([]model.Milestone, error) {
	query, args := `SELECT `+milestoneColumns+` FROM milestones ORDER BY project, created_at, id`, []any{}
	if project != "" {
		query, args = `SELECT `+milestoneColumns+` FROM milestones WHERE project = ? ORDER BY created_at, id`,
			[]any{project}
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read milestones of project %q: %w", project, err)
	}
	return scanAll(rows, scanMilestone)
}

func readMilestoneTasks(ctx context.Context, q querier, id model.MilestoneID) ([]model.Task, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE milestone = ? ORDER BY created_at, id`,
		string(id))
	if err != nil {
		return nil, fmt.Errorf("store: read tasks of milestone %q: %w", id, err)
	}
	return scanAll(rows, scanTask)
}

// Milestone reads one milestone; an unknown id is ErrNotFound.
func (s *Store) Milestone(ctx context.Context, id model.MilestoneID) (model.Milestone, error) {
	return readMilestone(ctx, s.db, id)
}

// Milestones reads the milestones of project oldest first, or of every project when project is "".
func (s *Store) Milestones(ctx context.Context, project string) ([]model.Milestone, error) {
	return readMilestones(ctx, s.db, project)
}

// MilestoneTasks reads every task of milestone id, the ones fanin queued for it included, oldest first.
func (s *Store) MilestoneTasks(ctx context.Context, id model.MilestoneID) ([]model.Task, error) {
	return readMilestoneTasks(ctx, s.db, id)
}

// Milestone reads one milestone inside the transaction.
func (t *Tx) Milestone(ctx context.Context, id model.MilestoneID) (model.Milestone, error) {
	return readMilestone(ctx, t.tx, id)
}

// Milestones reads the milestones of project inside the transaction, oldest first.
func (t *Tx) Milestones(ctx context.Context, project string) ([]model.Milestone, error) {
	return readMilestones(ctx, t.tx, project)
}

// MilestoneTasks reads every task of milestone id inside the transaction.
func (t *Tx) MilestoneTasks(ctx context.Context, id model.MilestoneID) ([]model.Task, error) {
	return readMilestoneTasks(ctx, t.tx, id)
}

// OpenMilestone reads the open milestone of project inside the transaction; ok is false when it has none.
func (t *Tx) OpenMilestone(ctx context.Context, project string) (m model.Milestone, ok bool, err error) {
	all, err := t.Milestones(ctx, project)
	if err != nil {
		return model.Milestone{}, false, err
	}
	for _, m := range all {
		if m.State.Open() {
			return m, true, nil
		}
	}
	return model.Milestone{}, false, nil
}

// CreateMilestone inserts m as planned with the next id "<project>-m<n>" and appends milestone_state.
func (t *Tx) CreateMilestone(ctx context.Context, m model.Milestone) (model.Milestone, error) {
	if m.Project == "" || m.Title == "" {
		return model.Milestone{}, fmt.Errorf("%w: milestone %q of project %q; set Milestone.Project and Title", ErrInvalid,
			m.Title, m.Project)
	}
	var n int
	if err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM milestones WHERE project = ?`, m.Project).Scan(&n); err != nil {
		return model.Milestone{}, fmt.Errorf("store: count milestones of project %q: %w", m.Project, err)
	}
	m.ID = model.MilestoneID(fmt.Sprintf("%s-m%d", m.Project, n+1))
	m.State, m.CreatedAt, m.UpdatedAt = model.MilestonePlanned, t.now, t.now
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO milestones (id, project, title, goal, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, string(m.ID), m.Project, m.Title, m.Goal, string(m.State), toDB(t.now),
		toDB(t.now)); err != nil {
		return model.Milestone{}, fmt.Errorf("store: create milestone %q: %w", m.ID, err)
	}
	return m, t.milestoneEvent(ctx, m, fmt.Sprintf("milestone %s created: %s", m.ID, m.Title))
}

// SetMilestoneState moves milestone id to state to, if the model allows it, and appends milestone_state with detail;
// a second open milestone of its project is ErrMilestoneOpen (MS-2).
func (t *Tx) SetMilestoneState(ctx context.Context, id model.MilestoneID, to model.MilestoneState,
	detail string) error {
	m, err := readMilestone(ctx, t.tx, id)
	if err != nil {
		return err
	}
	if err := m.State.CanTransition(to); err != nil {
		return fmt.Errorf("store: milestone %q: %w", id, err)
	}
	act, closed := toDB(m.ActivatedAt), toDB(m.ClosedAt)
	if to == model.MilestoneActive && m.ActivatedAt.IsZero() {
		act = toDB(t.now)
	}
	if to == model.MilestoneClosed {
		closed = toDB(t.now)
	}
	_, err = t.tx.ExecContext(ctx, `UPDATE milestones SET state = ?, updated_at = ?, activated_at = ?, closed_at = ?
		WHERE id = ?`, string(to), toDB(t.now), act, closed, string(id))
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return fmt.Errorf("%w: project %q, milestone %q; close or finish the open one first", ErrMilestoneOpen,
			m.Project, id)
	}
	if err != nil {
		return fmt.Errorf("store: set state of milestone %q: %w", id, err)
	}
	if detail == "" {
		detail = fmt.Sprintf("%s -> %s", m.State, to)
	}
	m.State = to
	return t.milestoneEvent(ctx, m, fmt.Sprintf("milestone %s: %s", id, detail))
}

// SetMilestoneReport records the latest acceptance report of milestone id and its failed rounds.
func (t *Tx) SetMilestoneReport(ctx context.Context, id model.MilestoneID, report string, rounds int) error {
	return t.updateMilestone(ctx, id, `report = ?, rounds = ?`, model.CapField(report), rounds)
}

// SetMilestoneRetro records the retrospective of milestone id (MS-13).
func (t *Tx) SetMilestoneRetro(ctx context.Context, id model.MilestoneID, retro string) error {
	return t.updateMilestone(ctx, id, `retro = ?`, model.CapField(retro))
}

func (t *Tx) updateMilestone(ctx context.Context, id model.MilestoneID, set string, args ...any) error {
	if _, err := readMilestone(ctx, t.tx, id); err != nil {
		return err
	}
	args = append(args, toDB(t.now), string(id))
	if _, err := t.tx.ExecContext(ctx, `UPDATE milestones SET `+set+`, updated_at = ? WHERE id = ?`, args...); err != nil {
		return fmt.Errorf("store: update milestone %q: %w", id, err)
	}
	return nil
}

func (t *Tx) milestoneEvent(ctx context.Context, m model.Milestone, detail string) error {
	_, err := t.AppendEvent(ctx, model.Event{Type: model.EventMilestoneState, Project: m.Project, Detail: detail,
		Attrs: model.Attrs{model.AttrMilestone: string(m.ID), model.AttrMilestoneState: string(m.State)}})
	return err
}

// SetTaskMilestone moves task id into milestone m, or out of any with ""; the caller checks the rules (MS-4).
func (t *Tx) SetTaskMilestone(ctx context.Context, id model.TaskID, m model.MilestoneID) error {
	return t.setTaskColumn(ctx, id, "milestone", string(m))
}

// SetTaskSize sets the size class of task id; an unknown size is ErrInvalid (MS-12).
func (t *Tx) SetTaskSize(ctx context.Context, id model.TaskID, size model.Size) error {
	if size != "" {
		if _, err := model.ParseSize(string(size)); err != nil {
			return fmt.Errorf("%w: task %q: %w", ErrInvalid, id, err)
		}
	}
	return t.setTaskColumn(ctx, id, "size", string(size))
}

func (t *Tx) setTaskColumn(ctx context.Context, id model.TaskID, col, v string) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET `+col+` = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, v, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set %s of task %q: %w", col, id, err)
	}
	return nil
}

// checkTaskEnums parses task's shape, state and size; an empty size is unset (SCENARIOS MS-12).
func checkTaskEnums(task model.Task) error {
	if _, err := model.ParseShape(string(task.Shape)); err != nil {
		return err
	}
	if _, err := model.ParseTaskState(string(task.State)); err != nil {
		return err
	}
	if task.Size == "" {
		return nil
	}
	_, err := model.ParseSize(string(task.Size))
	return err
}
