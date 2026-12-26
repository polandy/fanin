package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// learnTaskSelect reads learn rows with their task's state and the PR of the task or its newest run that reported one.
const learnTaskSelect = `SELECT l.task_id, l.project, l.cause, l.count, l.threshold, l.window_seconds, l.dropped,
	l.created_at, l.merge_commit, l.merged_at, l.kind, l.parent, l.verdict, l.evaluations, l.evaluated_at, t.state, COALESCE(NULLIF(t.pr, 0), (SELECT json_extract(r.result, '$.PR')
	FROM runs r WHERE r.task_id = t.id AND json_valid(r.result) AND json_extract(r.result, '$.PR') > 0
	ORDER BY r.started_at DESC LIMIT 1), 0)
	FROM learn_tasks l JOIN tasks t ON t.id = l.task_id`

// CreateLearn records the learn row of a task created in the same transaction (SCENARIOS LR-1).
func (t *Tx) CreateLearn(ctx context.Context, l model.LearnTask) error {
	_, rule := model.ReviewRuleOf(l.Cause)
	if l.TaskID == "" || l.Project == "" || l.Cause == "" ||
		l.Kind != model.LearnDiagnosis && !rule && !l.Cause.LearnCause() {
		return fmt.Errorf("%w: learn row of task %q project %q cause %q; set the task, the project and a lesson cause, an owner workaround kind or a review rule",
			ErrInvalid, l.TaskID, l.Project, l.Cause)
	}
	kind := cmp.Or(l.Kind, model.LearnFix)
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO learn_tasks (task_id, project, cause, count, threshold,
		window_seconds, dropped, created_at, kind, parent) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, string(l.TaskID),
		l.Project, string(l.Cause), l.Count, l.Threshold, int64(l.Window/time.Second), l.Dropped, toDB(t.now),
		string(kind), string(l.Parent)); err != nil {
		return fmt.Errorf("store: create the learn row of %s: %w", l.TaskID, err)
	}
	return nil
}

// LearnOf reads the learn rows of project and cause inside the transaction, oldest first; After stays nil.
func (t *Tx) LearnOf(ctx context.Context, project string, cause model.RedCause) ([]model.LearnRow, error) {
	rows, err := t.tx.QueryContext(ctx, learnTaskSelect+` WHERE l.project = ? AND l.cause = ? ORDER BY l.created_at,
		l.task_id`, project, string(cause))
	return scanLearnTasks(rows, err, project)
}

// LearnOf reads the learn rows of project and cause, oldest first; After stays nil.
func (s *Store) LearnOf(ctx context.Context, project string, cause model.RedCause) ([]model.LearnRow, error) {
	rows, err := s.db.QueryContext(ctx, learnTaskSelect+` WHERE l.project = ? AND l.cause = ? ORDER BY l.created_at,
		l.task_id`, project, string(cause))
	return scanLearnTasks(rows, err, project)
}

// LearnRows reads the learn rows of project ("" for all), newest first, each merged one with the red verdicts of its
// cause from the merge up to now, at most its window (SCENARIOS LR-9). A check row counts the leaking tasks
// instead (QL-43).
func (s *Store) LearnRows(ctx context.Context, project string, now time.Time) ([]model.LearnRow, error) {
	rows, err := s.db.QueryContext(ctx, learnTaskSelect+` WHERE (? = '' OR l.project = ?) ORDER BY l.created_at DESC,
		l.task_id DESC`, project, project)
	out, err := scanLearnTasks(rows, err, project)
	if err != nil {
		return nil, err
	}
	for i, l := range out {
		if !l.Merged() || l.Kind == model.LearnDiagnosis {
			continue
		}
		to := l.MergedAt.Add(l.Window)
		if now.Before(to) {
			to = now
		}
		var n int
		if rule, ok := model.ReviewRuleOf(l.Cause); ok {
			n, err = s.RuleTasks(ctx, l.Project, rule, l.MergedAt, to)
		} else {
			n, err = s.causeCount(ctx, l.Project, l.Cause, l.MergedAt, to)
		}
		if err != nil {
			return nil, err
		}
		out[i].After = &n
	}
	return out, nil
}

func scanLearnTasks(rows *sql.Rows, err error, project string) ([]model.LearnRow, error) {
	if err != nil {
		return nil, fmt.Errorf("store: read the learn tasks of %q: %w", project, err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.LearnRow, error) {
		var (
			l                       model.LearnRow
			id, cause, state        string
			window, created, merged int64
			kind, parent, verdict   string
			evaluated               int64
		)
		err := sc.Scan(&id, &l.Project, &cause, &l.Count, &l.Threshold, &window, &l.Dropped, &created,
			&l.MergeCommit, &merged, &kind, &parent, &verdict, &l.Evaluations, &evaluated, &state, &l.PR)
		l.TaskID, l.Cause, l.State = model.TaskID(id), model.RedCause(cause), model.TaskState(state)
		l.Kind, l.Parent, l.Verdict, l.EvaluatedAt = model.LearnKind(kind), model.TaskID(parent),
			model.LearnVerdict(verdict), fromDB(evaluated)
		l.Window, l.CreatedAt, l.MergedAt = time.Duration(window)*time.Second, fromDB(created), fromDB(merged)
		return l, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the learn tasks of %q: %w", project, err)
	}
	return out, nil
}

// MarkLearnMerged records the merge of task's PR at commit on its learn row; a task without one is left alone and a
// row that merged before keeps its first merge (SCENARIOS LR-5).
func (t *Tx) MarkLearnMerged(ctx context.Context, task model.TaskID, commit string) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE learn_tasks SET merge_commit = ?, merged_at = ?
		WHERE task_id = ? AND merged_at = 0`, commit, toDB(t.now), string(task)); err != nil {
		return fmt.Errorf("store: record the merge of learn task %s: %w", task, err)
	}
	return nil
}

// PRLearnCause is the cause of the open learn task whose PR is pr, "" when the PR belongs to none or to a check task
// (SCENARIOS LR-8, QL-42).
func (s *Store) PRLearnCause(ctx context.Context, project string, pr int) (model.RedCause, error) {
	var cause string
	err := s.db.QueryRowContext(ctx, `SELECT l.cause FROM learn_tasks l JOIN tasks t ON t.id = l.task_id
		WHERE t.project = ? AND l.cause NOT LIKE ? AND t.state NOT IN (?, ?, ?) AND (t.pr = ? OR EXISTS (SELECT 1 FROM runs r
		WHERE r.task_id = t.id AND json_valid(r.result) AND json_extract(r.result, '$.PR') = ?))
		ORDER BY t.created_at DESC LIMIT 1`, project, reviewCauses, string(model.TaskDone),
		string(model.TaskCanceled), string(model.TaskFailed), pr, pr).Scan(&cause)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: read the learn task of %s PR #%d: %w", project, pr, err)
	}
	return model.RedCause(cause), nil
}

// RedEvidence returns the newest n red verdicts of project with cause in (from, to], newest first, each with its
// task, PR and the verdict's cause and summary text (SCENARIOS LR-4).
func (s *Store) RedEvidence(ctx context.Context, project string, cause model.RedCause, from, to time.Time,
	n int) ([]model.RedEvidence, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.type_id = `+typeID+` AND e.at > ? AND e.at <= ?
		AND e.project_id = `+projectID+` ORDER BY e.seq DESC`,
		string(model.EventGateVerdict), toDB(from), toDB(to), project)
	if err != nil {
		return nil, fmt.Errorf("store: read the red evidence of %s %s: %w", project, cause, err)
	}
	evs, err := s.evq().all(ctx, rows)
	if err != nil {
		return nil, fmt.Errorf("store: read the red evidence of %s %s: %w", project, cause, err)
	}
	var out []model.RedEvidence
	for _, ev := range evs {
		if len(out) >= n {
			break
		}
		if c, ok := model.RedCauseOf(ev); !ok || c != cause {
			continue
		}
		e := model.RedEvidence{TaskID: ev.TaskID, At: ev.At}
		if v, err := model.GateVerdictOf(ev); err == nil {
			e.PR, e.Text = v.PR, v.Cause+" "+v.Summary
		}
		out = append(out, e)
	}
	return out, nil
}

// LearnMerged reads the merged learn rows of project without the check rows, oldest merge first; After stays nil
// (SCENARIOS LR-11).
func (s *Store) LearnMerged(ctx context.Context, project string) ([]model.LearnRow, error) {
	rows, err := s.db.QueryContext(ctx, learnTaskSelect+` WHERE l.project = ? AND l.merged_at > 0
		AND l.cause NOT LIKE ? ORDER BY l.merged_at, l.task_id`, project, reviewCauses)
	return scanLearnTasks(rows, err, project)
}

// ChecksMerged reads the merged check rows of project, oldest merge first; After stays nil (SCENARIOS QL-43).
func (s *Store) ChecksMerged(ctx context.Context, project string) ([]model.LearnRow, error) {
	rows, err := s.db.QueryContext(ctx, learnTaskSelect+` WHERE l.project = ? AND l.merged_at > 0
		AND l.cause LIKE ? ORDER BY l.merged_at, l.task_id`, project, reviewCauses)
	return scanLearnTasks(rows, err, project)
}

// SetLearnVerdict records the evaluation of learn task id: its verdict, how many evaluations found it inconclusive
// and when it ran (SCENARIOS LR-11).
func (t *Tx) SetLearnVerdict(ctx context.Context, id model.TaskID, v model.LearnVerdict, evaluations int) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE learn_tasks SET verdict = ?, evaluations = ?, evaluated_at = ?
		WHERE task_id = ?`, string(v), evaluations, toDB(t.now), string(id))
	if err != nil {
		return fmt.Errorf("store: record the verdict of learn task %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("%w: learn task %s has no learn row to record the verdict %q on; evaluate a learn task only",
			ErrNotFound, id, v)
	}
	return nil
}

// TasksCreated counts the tasks of project created in (from, to] that are not learn tasks: the work a cause is
// counted against (SCENARIOS LR-11).
func (s *Store) TasksCreated(ctx context.Context, project string, from, to time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE project = ? AND created_at > ?
		AND created_at <= ? AND labels NOT LIKE ?`, project, toDB(from), toDB(to), `%"`+model.LabelLearn+`"%`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count the tasks of %s: %w", project, err)
	}
	return n, nil
}

// causeCount counts the red verdicts of cause, or the owner interventions of its kind, in (from, to].
func (s *Store) causeCount(ctx context.Context, project string, cause model.RedCause, from, to time.Time) (int, error) {
	if cause.Intervention() {
		rows, err := s.Interventions(ctx, project, from, to)
		return len(slices.DeleteFunc(rows, func(r model.InterventionRow) bool { return r.Kind != string(cause) })), err
	}
	reds, err := s.RedCauses(ctx, project, from, to)
	return len(slices.DeleteFunc(reds, func(r model.RedCauseRow) bool { return r.Cause != cause })), err
}

// CauseCount counts the red verdicts of cause, or the owner interventions of its kind, in (from, to] (SCENARIOS LR-11).
func (s *Store) CauseCount(ctx context.Context, project string, cause model.RedCause, from, to time.Time) (int, error) {
	return s.causeCount(ctx, project, cause, from, to)
}

// LastLabeled reads the newest task of project carrying label; ok is false when none does (SCENARIOS LR-17).
func (s *Store) LastLabeled(ctx context.Context, project, label string) (model.Task, bool, error) {
	return lastLabeled(ctx, s.db, project, label)
}

// LastLabeled reads the newest task of project carrying label inside the transaction (SCENARIOS LR-17).
func (t *Tx) LastLabeled(ctx context.Context, project, label string) (model.Task, bool, error) {
	return lastLabeled(ctx, t.tx, project, label)
}

func lastLabeled(ctx context.Context, q querier, project, label string) (model.Task, bool, error) {
	task, err := scanTask(q.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE project = ?
		AND labels LIKE ? ORDER BY created_at DESC, id DESC LIMIT 1`, project, `%"`+label+`"%`))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Task{}, false, nil
	}
	if err != nil {
		return model.Task{}, false, fmt.Errorf("store: read the newest %s task of %s: %w", label, project, err)
	}
	return task, true, nil
}

// DiagnosisRows reads the diagnosis learn rows of every project, oldest first (SCENARIOS LR-25).
func (s *Store) DiagnosisRows(ctx context.Context) ([]model.LearnRow, error) {
	rows, err := s.db.QueryContext(ctx, learnTaskSelect+` WHERE l.kind = ? ORDER BY l.created_at, l.task_id`,
		string(model.LearnDiagnosis))
	return scanLearnTasks(rows, err, "")
}

// DiagnosisRows reads the diagnosis learn rows of every project inside the transaction, oldest first.
func (t *Tx) DiagnosisRows(ctx context.Context) ([]model.LearnRow, error) {
	rows, err := t.tx.QueryContext(ctx, learnTaskSelect+` WHERE l.kind = ? ORDER BY l.created_at, l.task_id`,
		string(model.LearnDiagnosis))
	return scanLearnTasks(rows, err, "")
}

// routeHits selects the cause hits of the route in (?1, ?2]: an answer counts only when the owner gave it.
const routeHits = ` FROM cause_hits h LEFT JOIN events e ON e.seq = h.seq WHERE h.at > ?1 AND h.at <= ?2 AND h.key != ''
	AND (h.key NOT LIKE 'answer:%'
		OR COALESCE(CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.answered_by') END, '') = ?3)`

// RouteCauses counts the recurring costs of every project in (from, to] as the diagnosis route sees them: an
// answer counts only when the owner gave it (SCENARIOS LR-25).
func (s *Store) RouteCauses(ctx context.Context, from, to time.Time) ([]model.CauseCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT h.key, COUNT(DISTINCT h.task_id), COUNT(*)`+routeHits+
		` GROUP BY h.key ORDER BY h.key`, toDB(from), toDB(to), string(model.AnswererOwner))
	if err != nil {
		return nil, fmt.Errorf("store: read the recurring owner costs: %w", err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.CauseCount, error) {
		var c model.CauseCount
		err := sc.Scan(&c.Key, &c.Tasks, &c.Events)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the recurring owner costs: %w", err)
	}
	return out, nil
}

// CauseProjects counts the distinct owner tasks per project behind the recurring cost key in (from, to], most first.
func (s *Store) CauseProjects(ctx context.Context, key string, from, to time.Time) ([]model.CauseProject, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT h.project, COUNT(DISTINCT h.task_id)`+routeHits+` AND h.key = ?4
		GROUP BY h.project ORDER BY 2 DESC, h.project`, toDB(from), toDB(to), string(model.AnswererOwner), key)
	if err != nil {
		return nil, fmt.Errorf("store: read the projects of the recurring cost %q: %w", key, err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.CauseProject, error) {
		var c model.CauseProject
		err := sc.Scan(&c.Project, &c.Tasks)
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the projects of the recurring cost %q: %w", key, err)
	}
	return out, nil
}

// CauseEvents reads the newest limit owner events behind the recurring cost key in (from, to], newest first: the
// question text of an answer, the command of an owner_intervened kind.
func (s *Store) CauseEvents(ctx context.Context, key string, from, to time.Time,
	limit int) ([]model.CauseEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT h.task_id, h.at, COALESCE(e.detail, ''),
		COALESCE(CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.kind') END, ''),
		COALESCE((SELECT q.question FROM owner_questions q WHERE json_valid(e.attrs)
			AND q.id = json_extract(e.attrs, '$.question')), '')`+routeHits+` AND h.key = ?4
		ORDER BY h.seq DESC LIMIT ?5`, toDB(from), toDB(to), string(model.AnswererOwner), key, limit)
	if err != nil {
		return nil, fmt.Errorf("store: read the events of the recurring cost %q: %w", key, err)
	}
	owner := model.IsOwnerCause(key)
	out, err := scanAll(rows, func(sc scanner) (model.CauseEvent, error) {
		var (
			c                    model.CauseEvent
			id, detail, kind, qs string
			at                   int64
		)
		err := sc.Scan(&id, &at, &detail, &kind, &qs)
		c.TaskID, c.At, c.Text = model.TaskID(id), fromDB(at), cmp.Or(qs, detail)
		if owner && kind != "" {
			c.Text = model.InterventionCommand(kind)
		}
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the events of the recurring cost %q: %w", key, err)
	}
	return out, nil
}
