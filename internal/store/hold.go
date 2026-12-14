package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// SetHold stores an active hold, with a new ID when hold.ID is empty, and appends hold_set. A ci hold needs its
// FixTask (see SCENARIOS MG-4, MG-8).
func (t *Tx) SetHold(ctx context.Context, hold model.Hold) (string, error) {
	if _, err := model.ParseHoldKind(string(hold.Kind)); err != nil {
		return "", fmt.Errorf("%w: hold: %w", ErrInvalid, err)
	}
	if hold.Project == "" {
		return "", fmt.Errorf("%w: hold %q has no project; set Hold.Project", ErrInvalid, hold.Kind)
	}
	if hold.Kind == model.HoldCI && hold.FixTask == "" {
		return "", fmt.Errorf("%w: %s hold of project %q has no fix task; set Hold.FixTask", ErrInvalid,
			hold.Kind, hold.Project)
	}
	if hold.Kind == model.HoldRelease && hold.PR <= 0 {
		return "", fmt.Errorf("%w: %s hold of project %q has no PR; set Hold.PR to the release PR", ErrInvalid,
			hold.Kind, hold.Project)
	}
	if hold.Scope == "" {
		hold.Scope = model.HoldScopeBase
	}
	if _, err := model.ParseHoldScope(string(hold.Scope)); err != nil {
		return "", fmt.Errorf("%w: hold: %w", ErrInvalid, err)
	}
	for _, pr := range hold.PRs {
		if pr < 1 {
			return "", fmt.Errorf("%w: hold of project %q lists PR %d; use PR numbers of 1 or more", ErrInvalid,
				hold.Project, pr)
		}
	}
	if hold.ID == "" {
		hold.ID = rand.Text()
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO holds (id, project, kind, reason, fix_task, created_at, lifted_at,
		base_sha, pr, scope, prs) VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`, hold.ID, hold.Project, string(hold.Kind),
		model.CapText(hold.Reason, model.HoldReasonCap), string(hold.FixTask), toDB(t.now), hold.BaseSHA,
		hold.PR, string(hold.Scope), joinPRs(hold.PRs)); err != nil {
		return "", fmt.Errorf("store: set %s hold of project %q: %w", hold.Kind, hold.Project, err)
	}
	if err := t.markFixLane(ctx, hold.Kind, hold.FixTask); err != nil {
		return "", err
	}
	detail := fmt.Sprintf("%s hold %s: %s", hold.Kind, hold.ID, hold.Reason)
	if hold.PR > 0 {
		detail += fmt.Sprintf(" (waits for #%d)", hold.PR)
	}
	_, err := t.AppendEvent(ctx, model.Event{
		Type: model.EventHoldSet, Project: hold.Project, TaskID: hold.FixTask,
		Detail: detail,
		Attrs:  holdAttrs(hold.Kind, hold.ID, hold.Reason),
	})
	return hold.ID, err
}

// holdAttrs are the attrs of a hold event; an empty reason adds none.
func holdAttrs(kind model.HoldKind, id, reason string) model.Attrs {
	a := model.Attrs{model.AttrHoldKind: string(kind), model.AttrHoldID: id}
	if reason != "" {
		a[model.AttrReason] = reason
	}
	return a
}

// markFixLane sets fix_lane on the fix task of a ci hold for good: lifting the hold does not take it back.
func (t *Tx) markFixLane(ctx context.Context, kind model.HoldKind, task model.TaskID) error {
	if kind != model.HoldCI || task == "" {
		return nil
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET fix_lane = 1 WHERE id = ?`, string(task)); err != nil {
		return fmt.Errorf("store: mark task %q as fix lane: %w", task, err)
	}
	return t.stampFixLane(ctx, task)
}

// LiftHold lifts one active hold and appends hold_lifted; other holds of the project stay.
func (t *Tx) LiftHold(ctx context.Context, id string) error { return t.LiftHoldBecause(ctx, id, "") }

// LiftHoldBecause is LiftHold whose hold_lifted detail ends in ": " and why, when why is set (see SCENARIOS MG-8).
func (t *Tx) LiftHoldBecause(ctx context.Context, id, why string) error {
	hold, err := scanHold(t.tx.QueryRowContext(ctx, `SELECT `+holdColumns+` FROM holds WHERE id = ? AND lifted_at = 0`,
		id))
	if err != nil {
		return notFound(err, "active hold", id)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE holds SET lifted_at = ? WHERE id = ?`, toDB(t.now), id); err != nil {
		return fmt.Errorf("store: lift hold %q: %w", id, err)
	}
	detail := fmt.Sprintf("%s hold %s lifted", hold.Kind, id)
	if why != "" {
		detail += ": " + why
	}
	if _, err = t.AppendEvent(ctx, model.Event{
		Type: model.EventHoldLifted, Project: hold.Project, TaskID: hold.FixTask, Detail: detail,
		Attrs: holdAttrs(hold.Kind, id, why),
	}); err != nil || hold.Kind != model.HoldCI || !strings.HasPrefix(hold.Reason, model.SharedRedPrefix) {
		return err
	}
	attrs := model.Attrs{model.AttrHoldID: id}
	if why != "" {
		attrs[model.AttrReason] = why
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventSharedRedLifted, Project: hold.Project,
		TaskID: hold.FixTask, Detail: detail, Attrs: attrs})
	return err
}

// SetHoldPRs rewrites the PR list of one active hold, as a shared red folding in another cause does (SCENARIOS FX-3).
func (t *Tx) SetHoldPRs(ctx context.Context, id string, prs []int) error {
	for _, pr := range prs {
		if pr < 1 {
			return fmt.Errorf("%w: hold %s lists PR %d; use PR numbers of 1 or more", ErrInvalid, id, pr)
		}
	}
	res, err := t.tx.ExecContext(ctx, `UPDATE holds SET prs = ? WHERE id = ? AND lifted_at = 0`, joinPRs(prs), id)
	if err != nil {
		return fmt.Errorf("store: set the PRs of hold %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: set the PRs of hold %q: %w", id, err)
	}
	if n == 0 {
		return notFound(sql.ErrNoRows, "active hold", id)
	}
	return nil
}

// SetHoldFix names task as the fix task of one active ci hold and appends hold_set, which arms the hold's re-read
// timer for the new task (see SCENARIOS MG-8).
func (t *Tx) SetHoldFix(ctx context.Context, id string, task model.TaskID) error {
	hold, err := scanHold(t.tx.QueryRowContext(ctx, `SELECT `+holdColumns+` FROM holds WHERE id = ? AND lifted_at = 0`,
		id))
	if err != nil {
		return notFound(err, "active hold", id)
	}
	if hold.Kind != model.HoldCI {
		return fmt.Errorf("%w: %s hold %s has no fix task; only a %s hold has one", ErrInvalid, hold.Kind, id,
			model.HoldCI)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE holds SET fix_task = ? WHERE id = ?`, string(task), id); err != nil {
		return fmt.Errorf("store: set the fix task of hold %q: %w", id, err)
	}
	if err := t.markFixLane(ctx, hold.Kind, task); err != nil {
		return err
	}
	if err := t.repointParked(ctx, hold, task); err != nil {
		return err
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventHoldSet, Project: hold.Project, TaskID: task,
		Detail: fmt.Sprintf("%s hold %s: fix task %s instead of %s", hold.Kind, id, task, hold.FixTask),
		Attrs:  holdAttrs(hold.Kind, id, fmt.Sprintf("fix task %s instead of %s", task, hold.FixTask))})
	return err
}

// LastCIBase returns the base head SHA of the project's newest ci hold that has one, lifted or not; "" when none.
func (s *Store) LastCIBase(ctx context.Context, project string) (string, error) {
	var sha string
	err := s.db.QueryRowContext(ctx, `SELECT base_sha FROM holds WHERE project = ? AND kind = ? AND base_sha != ''
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, project, string(model.HoldCI)).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: read the last ci hold base of project %q: %w", project, err)
	}
	return sha, nil
}

// SetHoldReason rewrites the reason of one active hold, as a failed post-merge hook does (see SCENARIOS MG-4).
func (t *Tx) SetHoldReason(ctx context.Context, id, reason string) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE holds SET reason = ? WHERE id = ? AND lifted_at = 0`,
		model.CapText(reason, model.HoldReasonCap), id)
	if err != nil {
		return fmt.Errorf("store: set the reason of hold %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: set the reason of hold %q: %w", id, err)
	}
	if n == 0 {
		return notFound(sql.ErrNoRows, "active hold", id)
	}
	return nil
}

const holdColumns = `id, project, kind, reason, fix_task, created_at, lifted_at, base_sha, pr, scope, prs`

// joinPRs stores a PR list as comma-separated numbers.
func joinPRs(prs []int) string {
	parts := make([]string, len(prs))
	for i, pr := range prs {
		parts[i] = strconv.Itoa(pr)
	}
	return strings.Join(parts, ",")
}

func splitPRs(id, s string) ([]int, error) {
	if s == "" {
		return nil, nil
	}
	var prs []int
	for _, part := range strings.Split(s, ",") {
		pr, err := strconv.Atoi(part)
		if err != nil {
			return nil, corrupt("hold", id, fmt.Errorf("PR list %q: %w", s, err))
		}
		prs = append(prs, pr)
	}
	return prs, nil
}

func scanHold(sc scanner) (model.Hold, error) {
	var (
		h               model.Hold
		kind, fix       string
		scope, prs      string
		created, lifted int64
	)
	if err := sc.Scan(&h.ID, &h.Project, &kind, &h.Reason, &fix, &created, &lifted, &h.BaseSHA,
		&h.PR, &scope, &prs); err != nil {
		return model.Hold{}, err
	}
	var err error
	if h.Kind, err = model.ParseHoldKind(kind); err != nil {
		return model.Hold{}, corrupt("hold", h.ID, err)
	}
	if h.Scope, err = model.ParseHoldScope(scope); err != nil {
		return model.Hold{}, corrupt("hold", h.ID, err)
	}
	if h.PRs, err = splitPRs(h.ID, prs); err != nil {
		return model.Hold{}, err
	}
	h.FixTask, h.CreatedAt, h.LiftedAt = model.TaskID(fix), fromDB(created), fromDB(lifted)
	return h, nil
}

// Holds returns the active holds of a project, oldest first.
func (s *Store) Holds(ctx context.Context, project string) ([]model.Hold, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+holdColumns+` FROM holds WHERE project = ? AND lifted_at = 0
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read holds of project %q: %w", project, err)
	}
	return scanAll(rows, scanHold)
}

// Holds returns the active holds of a project inside the transaction, oldest first.
func (t *Tx) Holds(ctx context.Context, project string) ([]model.Hold, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+holdColumns+` FROM holds WHERE project = ? AND lifted_at = 0
		ORDER BY created_at, id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read holds of project %q: %w", project, err)
	}
	return scanAll(rows, scanHold)
}

// AllHolds returns the active holds of every project inside the transaction, oldest first.
func (t *Tx) AllHolds(ctx context.Context) ([]model.Hold, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+holdColumns+` FROM holds WHERE lifted_at = 0
		ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: read active holds: %w", err)
	}
	return scanAll(rows, scanHold)
}

// AllHolds returns the active holds of every project, oldest first.
func (s *Store) AllHolds(ctx context.Context) ([]model.Hold, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+holdColumns+` FROM holds WHERE lifted_at = 0
		ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: read active holds: %w", err)
	}
	return scanAll(rows, scanHold)
}

// MergeHold returns the oldest active hold that stops task, whose PR is pr, from merging: any merge or stop hold, a
// ci hold unless task is its fix task, and a release hold unless pr is its PR. ok is false when nothing stops the
// merge (see SCENARIOS MG-4, MG-8, MG-9, MG-31).
func (s *Store) MergeHold(ctx context.Context, project string, task model.TaskID, pr int) (hold model.Hold, ok bool,
	err error) {
	return s.MergeHoldThrough(ctx, project, task, pr, false)
}

// MergeHoldThrough is MergeHold that ignores every ci hold when ciThrough is set (see SCENARIOS MG-8).
func (s *Store) MergeHoldThrough(ctx context.Context, project string, task model.TaskID, pr int, ciThrough bool) (
	hold model.Hold, ok bool, err error) {
	return s.firstHold(ctx, project, func(h model.Hold) bool {
		return (h.Kind != model.HoldCI || !ciThrough) && h.StopsMerge(task, pr)
	})
}

// DispatchHold returns the oldest active hold that stops a fresh worker for task: any stop hold, and a ci hold
// unless task is its fix task. ok is false when the worker may start (see SCENARIOS MG-8, MG-9).
func (s *Store) DispatchHold(ctx context.Context, project string, task model.TaskID) (hold model.Hold, ok bool,
	err error) {
	return s.DispatchHoldThrough(ctx, project, task, false)
}

// DispatchHoldThrough is DispatchHold that ignores every ci hold when ciThrough is set (see SCENARIOS MG-8).
func (s *Store) DispatchHoldThrough(ctx context.Context, project string, task model.TaskID, ciThrough bool) (
	hold model.Hold, ok bool, err error) {
	return s.firstHold(ctx, project, func(h model.Hold) bool {
		return h.Kind == model.HoldStop || h.Kind == model.HoldCI && !ciThrough && h.FixTask != task
	})
}

func (s *Store) firstHold(ctx context.Context, project string, blocks func(model.Hold) bool) (model.Hold, bool,
	error) {
	holds, err := s.Holds(ctx, project)
	if err != nil {
		return model.Hold{}, false, err
	}
	for _, h := range holds {
		if blocks(h) {
			return h, true, nil
		}
	}
	return model.Hold{}, false, nil
}

// repointParked moves the base-check waits of tasks parked on hold from its old fix task to task and rewrites their
// parked detail to name it (SCENARIOS GH-73).
func (t *Tx) repointParked(ctx context.Context, hold model.Hold, task model.TaskID) error {
	if hold.FixTask == "" || hold.FixTask == task {
		return nil
	}
	rows, err := t.tx.QueryContext(ctx, `SELECT DISTINCT w.task_id FROM suspect_waits w JOIN suspect_tests s
		ON s.project = w.project AND s.test = w.test JOIN tasks k ON k.id = w.task_id AND k.state = ?
		WHERE s.project = ? AND s.fix_task = ? AND s.test LIKE ?
		ORDER BY w.task_id`, string(model.TaskPaused), hold.Project, string(hold.FixTask), model.HoldCheckKey+"%")
	if err != nil {
		return fmt.Errorf("store: read the tasks parked on hold %q: %w", hold.ID, err)
	}
	parked, err := scanAll(rows, func(row scanner) (model.TaskID, error) {
		var id string
		err := row.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE suspect_tests SET fix_task = ? WHERE project = ? AND fix_task = ?
		AND test LIKE ?`, string(task), hold.Project, string(hold.FixTask), model.HoldCheckKey+"%"); err != nil {
		return fmt.Errorf("store: point the parked tasks of hold %q at fix task %q: %w", hold.ID, task, err)
	}
	oldPart, newPart := fmt.Sprintf(model.HoldParkedFix, hold.FixTask), fmt.Sprintf(model.HoldParkedFix, task)
	for _, id := range parked {
		ev, err := t.LastTaskEvent(ctx, id, model.EventTaskState)
		if errors.Is(err, ErrNotFound) || (err == nil && !strings.Contains(ev.Detail, oldPart)) {
			continue
		}
		if err != nil {
			return fmt.Errorf("store: read the parked message of task %q: %w", id, err)
		}
		if _, err := t.AppendEvent(ctx, model.Event{Type: model.EventTaskState, Project: hold.Project, TaskID: id,
			Detail: strings.Replace(ev.Detail, oldPart, newPart, 1), From: model.TaskPaused, To: model.TaskPaused,
			Attrs: ev.Attrs}); err != nil {
			return err
		}
	}
	return nil
}
