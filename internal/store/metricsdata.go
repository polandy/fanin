package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// MetricsData is what the Prometheus endpoint adds to the event counts: derived rows read at scrape time, so a
// restart changes no series.
type MetricsData struct {
	// Tasks are the facts of every task.
	Tasks []model.TaskFacts
	// Runs are the run facts.
	Runs []model.RunFacts
	// Reviews counts review_result events per project and verdict.
	Reviews []Count
	// CIRuns counts stored CI runs per project and conclusion.
	CIRuns []Count
	// CIFlakes and CIReverts count flaky runs and seen reverts per project; Key is empty.
	CIFlakes, CIReverts []Count
	// QuestionWaits are the waits of answered real questions in seconds.
	QuestionWaits []float64
	// Capacity is the slots each host offers now; an unreachable host offers none.
	Capacity map[string]int
	// SlotsBusy counts the open runs per host.
	SlotsBusy map[string]int
	// SlotBusySeconds sums the busy slot-seconds per host over every stored hour.
	SlotBusySeconds map[string]int64
	// OldestQueued is when the oldest queued task was created; zero without one.
	OldestQueued time.Time
	// StateSince lists, per project and open state, since when its longest-waiting task has been in it (OB-37).
	StateSince []StateSince
	// RollupAt is the time the slot hours are computed up to; zero before the first update.
	RollupAt time.Time
}

// StateSince is the oldest state_since among a project's open tasks in one state.
type StateSince struct {
	Project, State string
	Since          time.Time
}

// ciCountsSQL is every stored CI run, single and folded: project, conclusion code, runs n and flakes.
const ciCountsSQL = `SELECT h.project, r.conclusion, 1 AS n, r.flake != 0 AS flakes FROM ci_runs r
	JOIN ci_heads h ON h.id = r.head_id
	UNION ALL SELECT project, conclusion, runs, flakes FROM ci_daily`

// ciConclusionLabel names the conclusion code; an unknown code is NULL and fails the scan.
var ciConclusionLabel = func() string {
	q := "CASE conclusion"
	for _, c := range model.CIConclusions() {
		code, err := model.CIConclusionCode(c)
		if err != nil {
			panic(err)
		}
		q += fmt.Sprintf(" WHEN %d THEN '%s'", code, c)
	}
	return q + " END"
}()

// MetricsData reads the derived rows of the metrics endpoint.
func (s *Store) MetricsData(ctx context.Context) (MetricsData, error) {
	var d MetricsData
	rows, err := s.db.QueryContext(ctx, taskFactsSQL+` ORDER BY created_at, task_id`)
	if err != nil {
		return d, fmt.Errorf("store: read the task facts for the metrics: %w", err)
	}
	if d.Tasks, err = scanAll(rows, scanTaskFacts); err != nil {
		return d, fmt.Errorf("store: read the task facts for the metrics: %w", err)
	}
	if d.Runs, err = s.allRunFacts(ctx); err != nil {
		return d, err
	}
	for _, q := range []struct {
		dst   *[]Count
		what  string
		query string
	}{
		{&d.Reviews, "reviews per verdict", `SELECT ` + projectName + `, COALESCE(CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.verdict') END, ''),
			COUNT(*) FROM events e WHERE e.type_id = (SELECT id FROM event_types WHERE name = '` +
			string(model.EventReviewResult) + `') GROUP BY 1, 2 ORDER BY 1, 2`},
		{&d.CIRuns, "CI runs per conclusion", `SELECT project, ` + ciConclusionLabel + `, SUM(n) FROM (` + ciCountsSQL +
			`) GROUP BY 1, 2 ORDER BY 1, 2`},
		{&d.CIFlakes, "CI flakes", `SELECT project, '', SUM(flakes) FROM (` + ciCountsSQL +
			`) GROUP BY 1 HAVING SUM(flakes) > 0 ORDER BY 1`},
		{&d.CIReverts, "CI reverts", `SELECT project, '', COUNT(*) FROM ci_reverts GROUP BY 1 ORDER BY 1`},
	} {
		if *q.dst, err = s.counts(ctx, q.what, q.query); err != nil {
			return d, err
		}
	}
	if d.QuestionWaits, err = s.questionWaits(ctx); err != nil {
		return d, err
	}
	if err := s.slotMetrics(ctx, &d); err != nil {
		return d, err
	}
	ages, err := s.db.QueryContext(ctx, `SELECT project, state, MIN(COALESCE(NULLIF(state_since, 0), created_at)) FROM tasks WHERE state NOT IN (?, ?)
		GROUP BY project, state ORDER BY project, state`, string(model.TaskDone), string(model.TaskCanceled))
	if err != nil {
		return d, fmt.Errorf("store: read the state ages for the metrics: %w", err)
	}
	if d.StateSince, err = scanAll(ages, func(sc scanner) (StateSince, error) {
		var r StateSince
		var at int64
		err := sc.Scan(&r.Project, &r.State, &at)
		r.Since = fromDB(at)
		return r, err
	}); err != nil {
		return d, fmt.Errorf("store: read the state ages for the metrics: %w", err)
	}
	var oldest, horizon int64
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(created_at), 0),
		(SELECT slot_horizon FROM stats_state WHERE id = 1) FROM tasks WHERE state = ?`, string(model.TaskQueued)).
		Scan(&oldest, &horizon)
	if err != nil {
		return d, fmt.Errorf("store: read the oldest queued task and the rollup mark: %w", err)
	}
	d.OldestQueued, d.RollupAt = fromDB(oldest), fromDB(horizon)
	return d, nil
}

func (s *Store) allRunFacts(ctx context.Context) ([]model.RunFacts, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, task_id, project, host, model, started_at, ended_at, state,
		implementation_tokens, fix_tokens, nudge_tokens, billable_tokens, usd_eq, facts_version FROM run_facts
		ORDER BY started_at, run_id`)
	if err != nil {
		return nil, fmt.Errorf("store: read the run facts for the metrics: %w", err)
	}
	out, err := scanAll(rows, scanRunFacts)
	if err != nil {
		return nil, fmt.Errorf("store: read the run facts for the metrics: %w", err)
	}
	return out, nil
}

// questionWaits pairs the question events of each task like the facts do and returns the waits of real questions.
func (s *Store) questionWaits(ctx context.Context) ([]float64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e
		WHERE e.type_id IN (SELECT id FROM event_types WHERE name IN (?, ?)) ORDER BY e.task_id, e.seq`,
		string(model.EventQuestionAsked), string(model.EventQuestionAnswered))
	if err != nil {
		return nil, fmt.Errorf("store: read the question events for the metrics: %w", err)
	}
	evs, err := s.evq().all(ctx, rows)
	if err != nil {
		return nil, fmt.Errorf("store: read the question events for the metrics: %w", err)
	}
	var out []float64
	for i := 0; i < len(evs); {
		j := i
		for j < len(evs) && evs[j].TaskID == evs[i].TaskID {
			j++
		}
		for _, w := range model.QuestionWaits(evs[i:j]) {
			out = append(out, w.Seconds())
		}
		i = j
	}
	return out, nil
}

func (s *Store) slotMetrics(ctx context.Context, d *MetricsData) error {
	changes, err := capacityChanges(ctx, s.evq(), 0)
	if err != nil {
		return err
	}
	d.Capacity, d.SlotsBusy, d.SlotBusySeconds = map[string]int{}, map[string]int{}, map[string]int64{}
	for _, c := range changes {
		d.Capacity[c.Host] = 0
		if c.Reachable {
			d.Capacity[c.Host] = c.Slots
		}
	}
	busy, err := s.db.QueryContext(ctx, `SELECT CASE host WHEN '' THEN ? ELSE host END AS counted, COUNT(*) FROM run_facts
		WHERE started_at > 0 AND ended_at = 0 GROUP BY counted`, model.LocalHost)
	if err != nil {
		return fmt.Errorf("store: read the busy slots for the metrics: %w", err)
	}
	if err := fillHostInts(busy, func(h string, n int64) { d.SlotsBusy[h] = int(n) }); err != nil {
		return err
	}
	sum, err := s.db.QueryContext(ctx, `SELECT host, SUM(busy_seconds) FROM slot_hourly GROUP BY host`)
	if err != nil {
		return fmt.Errorf("store: read the busy slot seconds for the metrics: %w", err)
	}
	return fillHostInts(sum, func(h string, n int64) { d.SlotBusySeconds[h] = n })
}

func fillHostInts(rows *sql.Rows, put func(string, int64)) error {
	type hostN struct {
		host string
		n    int64
	}
	got, err := scanAll(rows, func(sc scanner) (hostN, error) {
		var r hostN
		return r, sc.Scan(&r.host, &r.n)
	})
	if err != nil {
		return fmt.Errorf("store: read a per-host metric: %w", err)
	}
	for _, r := range got {
		put(r.host, r.n)
	}
	return nil
}
