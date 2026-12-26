package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ArchiveBatchTasks is how many tasks one archive batch moves in one transaction (ADR-0022).
const ArchiveBatchTasks = 100

// archiveRuns selects the rows of the task's runs; archiveTask the rows of the task itself.
const (
	archiveTask = `task_id = ?1`
	archiveRuns = `run_id IN (SELECT id FROM runs WHERE task_id = ?1)`
)

// The archived tables other entries refer to.
const (
	tableTasks  = "tasks"
	tableRuns   = "runs"
	tableEvents = "events"
)

// ArchiveFiles is the archive directory the store writes to and reads from; archive.Dir is the one fanind uses.
type ArchiveFiles interface {
	// Merge puts lines into the file name, replacing the same tasks, and reads the file back; an error means the
	// file may not hold them.
	Merge(name string, lines []model.ArchiveLine) error
	// Find reads the line of task from the file name.
	Find(name, task string) (model.ArchiveLine, error)
}

// archiveTable is one table an archived task has rows in: where selects them by task id, move deletes them from
// the live store once the archive file holds them; the others are copied and stay live.
type archiveTable struct {
	name, where string
	move        bool
}

// archiveReads replace the plain row copy of a table: events are archived by name (type, project, run id), so a
// line never holds dictionary ids.
var archiveReads = map[string]string{
	tableEvents: `SELECT e.seq, ` + typeName + ` AS type, ` + projectName + ` AS project, e.task_id, ` + runIDExpr +
		` AS run_id, e.at, e.detail, e.from_state, e.to_state, e.actor, e.attrs FROM events e
		WHERE e.task_id = ?1 ORDER BY e.seq`,
}

// archiveTables are the tables of an archive line, parents first: the order rows are put back in.
var archiveTables = []archiveTable{
	{tableTasks, `id = ?1`, true},
	{tableRuns, archiveTask, true},
	{"run_progress", archiveRuns, true},
	{"run_transcript", archiveRuns, true},
	{"run_phase", archiveRuns, true},
	{"run_stacks", archiveRuns, true},
	{tableEvents, archiveTask, true},
	{"owner_questions", archiveTask, true},
	{"decisions", archiveTask, true},
	{"plans", archiveTask, true},
	{"task_edits", archiveTask, true},
	{"task_files", archiveTask, true},
	{"task_attachments", archiveTask, true},
	{"blocker_ledgers", archiveTask, true},
	{"task_loop", archiveTask, true},
	{"task_gate", archiveTask, true},
	{"number_reservations", archiveTask, true},
	{"queue_wait", archiveTask, true},
	{"queue_wait_at", archiveTask, true},
	{"scope_self_widened", archiveTask, true},
	{"budget_checks", archiveTask, true},
	{"token_usage", archiveTask, false},
	{"verify_runs", archiveTask, false},
	{"pruned_tasks", archiveTask, false},
}

// ArchiveBatch is one call of ArchiveTasks: tasks that finished before Before, at most Limit, into Files.
type ArchiveBatch struct {
	Before time.Time
	Limit  int
	Files  ArchiveFiles
}

// Archived is what one ArchiveTasks batch did: tasks moved, archive files written, and tasks left live because
// they changed between the copy and the delete (the next batch takes them again).
type Archived struct {
	Tasks, Files, Changed int
}

// Full reports whether the batch reached its limit, so another batch may find more.
func (a Archived) Full(b ArchiveBatch) bool { return b.Limit > 0 && a.Tasks+a.Changed >= b.Limit }

// ArchiveTasks moves one batch of finished tasks out of the live store (ADR-0022, SCENARIOS OB-40, OB-42): a
// done or canceled task whose facts finished before b.Before, whose events lie at or below the stats watermark and
// that nothing live still names (a milestone, a learn task, a lease, a timer, an open question, an active hold or a
// project lock). It writes each task's rows as one line into the archive file of its project and finish month,
// reads the file back, and only then deletes the moved rows and leaves a tombstone, in one transaction. A write or
// verify failure deletes nothing; a task whose rows changed after the copy stays live and counts as Changed.
func (s *Store) ArchiveTasks(ctx context.Context, b ArchiveBatch) (Archived, error) {
	if b.Before.IsZero() || b.Limit < 1 || b.Files == nil {
		return Archived{}, fmt.Errorf("%w: archive batch before %v, limit %d, files set %t; set all three", ErrInvalid,
			b.Before, b.Limit, b.Files != nil)
	}
	lines, err := s.archiveLines(ctx, b)
	if err != nil || len(lines) == 0 {
		return Archived{}, err
	}
	fileOf, err := writeArchive(b.Files, lines)
	if err != nil {
		return Archived{}, err
	}
	out := Archived{Files: len(slices.Compact(slices.Sorted(maps.Values(fileOf))))}
	err = s.inTx(ctx, named("ArchiveTasks"), nil, func(tx *sql.Tx) error {
		out.Tasks, out.Changed = 0, 0
		now := s.clock.Now()
		for _, l := range lines {
			moved, err := dropArchived(ctx, tx, l, fileOf[l.Task], now)
			if err != nil {
				return err
			}
			if moved {
				out.Tasks++
			} else {
				out.Changed++
			}
		}
		return nil
	})
	if err != nil {
		return Archived{}, fmt.Errorf("store: delete %d archived tasks, the archive files stay and the next pass "+
			"writes them again: %w", len(lines), err)
	}
	return out, nil
}

// writeArchive merges lines into their project and month files, verified, and returns each task's file name.
func writeArchive(files ArchiveFiles, lines []model.ArchiveLine) (map[string]string, error) {
	byFile := map[string][]model.ArchiveLine{}
	fileOf := make(map[string]string, len(lines))
	for _, l := range lines {
		name, err := model.ArchiveFileName(l.Project, fromDB(l.FinishedAt))
		if err != nil {
			return nil, fmt.Errorf("store: archive task %s: %w", l.Task, err)
		}
		byFile[name] = append(byFile[name], l)
		fileOf[l.Task] = name
	}
	for _, name := range slices.Sorted(maps.Keys(byFile)) {
		if err := files.Merge(name, byFile[name]); err != nil {
			return nil, fmt.Errorf("store: archive %d tasks to %s, nothing deleted: %w", len(byFile[name]), name, err)
		}
	}
	return fileOf, nil
}

// archiveLines reads the rows of up to b.Limit archivable tasks on one snapshot of the reader.
func (s *Store) archiveLines(ctx context.Context, b ArchiveBatch) (lines []model.ArchiveLine, err error) {
	tx, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin the archive read: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && err == nil {
			err = fmt.Errorf("store: end the archive read: %w", rbErr)
		}
	}()
	ids, err := archivable(ctx, tx, b.Before, "", b.Limit)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		l, err := readArchiveLine(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	return lines, nil
}

// archivable lists the tasks ArchiveTasks may move, oldest finish first; only names one task, "" all.
func archivable(ctx context.Context, q querier, before time.Time, only model.TaskID, limit int) ([]model.TaskID, error) {
	var last int64
	var version int
	if err := q.QueryRowContext(ctx, `SELECT last_seq, facts_version FROM stats_state WHERE id = 1`).
		Scan(&last, &version); err != nil {
		return nil, fmt.Errorf("store: read the stats watermark: %w", err)
	}
	if version != model.FactsVersion {
		return nil, nil
	}
	var terminal []any
	for _, st := range model.AllTaskStates {
		if st.Terminal() {
			terminal = append(terminal, string(st))
		}
	}
	args := append([]any{toDB(before), last, string(only), limit}, terminal...)
	rows, err := q.QueryContext(ctx, `SELECT t.id FROM tasks t JOIN task_facts f ON f.task_id = t.id
		WHERE f.finished_at > 0 AND f.finished_at < ?1 AND t.milestone = '' AND (?3 = '' OR t.id = ?3)
		AND t.state IN (`+placeholders(5, len(terminal))+`)
		AND NOT EXISTS (SELECT 1 FROM events e WHERE e.task_id = t.id AND e.seq > ?2)
		AND NOT EXISTS (SELECT 1 FROM leases WHERE task_id = t.id)
		AND NOT EXISTS (SELECT 1 FROM learn_tasks WHERE task_id = t.id)
		AND NOT EXISTS (SELECT 1 FROM timers WHERE task_id = t.id)
		AND NOT EXISTS (SELECT 1 FROM owner_questions WHERE task_id = t.id AND answered_at = 0)
		AND NOT EXISTS (SELECT 1 FROM holds WHERE fix_task = t.id AND lifted_at = 0)
		AND NOT EXISTS (SELECT 1 FROM project_locks WHERE holder = t.id)
		ORDER BY f.finished_at, t.id LIMIT ?4`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list the tasks to archive before %s: %w", before.Format(time.RFC3339), err)
	}
	return scanAll(rows, scanTaskID)
}

// placeholders returns n numbered parameters from ?from on, comma separated.
func placeholders(from, n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("?%d", from+i)
	}
	return strings.Join(out, ", ")
}

// readArchiveLine reads every row of task id in archiveTables.
func readArchiveLine(ctx context.Context, q querier, id model.TaskID) (model.ArchiveLine, error) {
	l := model.ArchiveLine{Task: string(id), Tables: map[string][]model.ArchiveRow{}}
	if err := q.QueryRowContext(ctx, `SELECT t.project, f.finished_at FROM tasks t JOIN task_facts f ON f.task_id = t.id
		WHERE t.id = ?`, string(id)).Scan(&l.Project, &l.FinishedAt); err != nil {
		return model.ArchiveLine{}, notFound(err, "archivable task", string(id))
	}
	for _, t := range archiveTables {
		rows, err := readRows(ctx, q, t, id)
		if err != nil {
			return model.ArchiveLine{}, err
		}
		if len(rows) > 0 {
			l.Tables[t.name] = rows
		}
	}
	return l, nil
}

// readRows reads the rows of task id in table t as column maps, in rowid order.
func readRows(ctx context.Context, q querier, t archiveTable, id model.TaskID) ([]model.ArchiveRow, error) {
	query, ok := archiveReads[t.name]
	if !ok {
		query = `SELECT * FROM ` + t.name + ` WHERE ` + t.where + ` ORDER BY rowid`
	}
	rows, err := q.QueryContext(ctx, query, string(id))
	if err != nil {
		return nil, fmt.Errorf("store: read the %s rows of task %q to archive: %w", t.name, id, err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, fmt.Errorf("store: read the columns of %s: %w", t.name, err)
	}
	var out []model.ArchiveRow
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, fmt.Errorf("store: scan a %s row of task %q: %w", t.name, id, err)
		}
		r := make(model.ArchiveRow, len(cols))
		for i, c := range cols {
			r[c] = vals[i]
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the %s rows of task %q: %w", t.name, id, err)
	}
	return out, nil
}

// dropArchived deletes the moved rows of the archived line l and writes its tombstone, once the task still
// qualifies and its rows read the same as the archived line; otherwise it leaves the task live and reports false.
func dropArchived(ctx context.Context, tx *sql.Tx, l model.ArchiveLine, file string, now time.Time) (bool, error) {
	id := model.TaskID(l.Task)
	ids, err := archivable(ctx, tx, fromDB(l.FinishedAt+1), id, 1)
	if err != nil || len(ids) == 0 {
		return false, err
	}
	cur, err := readArchiveLine(ctx, tx, id)
	if err != nil {
		return false, err
	}
	same, err := sameLine(cur, l)
	if err != nil || !same {
		return false, err
	}
	task, err := readTask(ctx, tx, id)
	if err != nil {
		return false, err
	}
	after, err := json.Marshal(nonNil(task.After))
	if err != nil {
		return false, fmt.Errorf("store: encode the waits of task %q: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_tombstones (id, project, title, state, pr, superseded_by,
		after_ids, created_at, finished_at, archived_at, archive_file, origin) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(id), task.Project, task.Title, string(task.State), task.PR, string(task.SupersededBy), string(after),
		toDB(task.CreatedAt), l.FinishedAt, toDB(now), file, string(originOf(task))); err != nil {
		return false, fmt.Errorf("store: write the tombstone of task %q: %w", id, err)
	}
	for _, t := range slices.Backward(archiveTables) {
		if !t.move {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t.name+` WHERE `+t.where, string(id)); err != nil {
			return false, fmt.Errorf("store: delete the archived %s rows of task %q: %w", t.name, id, err)
		}
	}
	if err := afterEventsDeleted(ctx, tx); err != nil {
		return false, err
	}
	return true, nil
}

// sameLine reports whether a and b encode to the same bytes.
func sameLine(a, b model.ArchiveLine) (bool, error) {
	ab, err := a.Encode()
	if err != nil {
		return false, err
	}
	bb, err := b.Encode()
	if err != nil {
		return false, err
	}
	return bytes.Equal(ab, bb), nil
}
