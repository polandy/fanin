package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	ciDailyTable     = "ci_daily"
	ciHeadsMigration = "0088"
	ciLegacyTable    = "ci_runs_v1"
)

// seedCIRun writes one detail run straight into the tables, for readers that filter by branch.
func seedCIRun(t *testing.T, s *Store, taskID, head string, c model.CIConclusion, branch model.CIBranch, at time.Time) {
	t.Helper()
	ctx := context.Background()
	code, err := model.CIConclusionCode(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT OR IGNORE INTO ci_heads (project, task_id, pr, head, branch) VALUES ('p', ?, 1, ?, ?)`,
			[]any{taskID, head, string(branch)}},
		{`INSERT OR IGNORE INTO ci_checks (name) VALUES ('ci')`, nil},
		{`INSERT INTO ci_runs (head_id, check_id, finished_at, started_at, duration_ns, conclusion, reason, flake)
			VALUES ((SELECT id FROM ci_heads WHERE project = 'p' AND head = ?), (SELECT id FROM ci_checks WHERE name = 'ci'),
			?, 0, 0, ?, 0, 0)`, []any{head, toDB(at), code}},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed CI run: %v", err)
		}
	}
}

func ciDays(t *testing.T, s *Store) []model.CIDay {
	t.Helper()
	days, err := s.CIDaily(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	return days
}

// dayCounts groups detail runs like the fold does.
func dayCounts(runs []model.CIRun) []model.CIDay {
	idx := map[string]int{}
	var out []model.CIDay
	for _, r := range runs {
		day := r.FinishedAt.Truncate(model.Day)
		k := fmt.Sprintf("%d/%s/%s/%s", day.UnixNano(), r.Check, r.Conclusion, r.Reason)
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, model.CIDay{Day: day, Project: r.Project, Check: r.Check, Conclusion: r.Conclusion,
				Reason: r.Reason})
		}
		out[i].Runs++
		if r.Flake {
			out[i].Flakes++
		}
		out[i].DurationSum += r.Duration
	}
	key := func(d model.CIDay) string {
		c, _ := model.CIConclusionCode(d.Conclusion)
		r, _ := model.CIReasonCode(d.Reason)
		return fmt.Sprintf("%020d/%s/%d/%d", d.Day.UnixNano(), d.Check, c, r)
	}
	sort.Slice(out, func(i, j int) bool { return key(out[i]) < key(out[j]) })
	return out
}

func TestCIFold(t *testing.T) {
	ctx := context.Background()
	// seedDays records red and green runs on three days, a flake among them, all still in the detail window.
	seedDays := func(t *testing.T, s *Store) {
		t.Helper()
		for d := 0; d < 3; d++ {
			at := t0.Add(time.Duration(d) * model.Day)
			head := fmt.Sprintf("h%d", d)
			observe(t, s, head, ciTitle, ciRun(ciCheck, head, model.CIConclusionFailure, at),
				ciRun(ciCheck, head, model.CIConclusionSuccess, at.Add(time.Hour)),
				ciRun("lint", head, model.CIConclusionSuccess, at.Add(2*time.Hour)),
				ciRun("lint", head, model.CIConclusionCancelled, at.Add(3*time.Hour)))
		}
	}
	t.Run("CI-5_the_fold_gives_the_per_day_counts_of_the_detail_rows", func(t *testing.T) {
		s, clk := newStore(t)
		seedDays(t, s)
		want := dayCounts(ciRuns(t, s))
		if len(ciDays(t, s)) != 0 {
			t.Fatal("CI-5: daily rows before the detail window passed")
		}
		clk.Advance(model.CIDetailRetention + 4*model.Day)
		observe(t, s, "h9", ciTitle)
		if got := ciRuns(t, s); len(got) != 0 {
			t.Errorf("CI-5: detail rows after the fold = %+v, want none", got)
		}
		if diff := cmp.Diff(want, ciDays(t, s)); diff != "" {
			t.Errorf("CI-5: daily rows (-detail counts +fold):\n%s", diff)
		}
		var heads int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ci_heads`).Scan(&heads); err != nil {
			t.Fatal(err)
		}
		if heads != 0 {
			t.Errorf("CI-5: %d heads left without runs, want 0", heads)
		}
	})
	t.Run("CI-5_a_re_read_of_a_folded_run_is_not_counted_twice", func(t *testing.T) {
		s, clk := newStore(t)
		red := ciRun(ciCheck, "h1", model.CIConclusionFailure, t0)
		observe(t, s, "h1", ciTitle, red)
		clk.Advance(model.CIDetailRetention + 2*model.Day)
		observe(t, s, "h1", ciTitle, red)
		observe(t, s, "h1", ciTitle, red)
		if got := ciRuns(t, s); len(got) != 0 {
			t.Errorf("CI-5: a folded run came back as a detail row: %+v", got)
		}
		if got := ciDays(t, s); len(got) != 1 || got[0].Runs != 1 {
			t.Errorf("CI-5: daily rows = %+v, want one day with one run", got)
		}
	})
	t.Run("CI-5_history_across_the_fold_boundary_has_no_gap_and_no_double_count", func(t *testing.T) {
		s, clk := newStore(t)
		seedDays(t, s)
		from, to := t0.Add(-model.Day), t0.Add(model.CIDetailRetention+10*model.Day)
		before, err := s.statsDataUncached(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		// Day 2 stays in detail: the fold cuts between day 1 and day 2.
		clk.Advance(model.CIDetailRetention + 2*model.Day)
		observe(t, s, "h1", ciTitle)
		if n := len(ciRuns(t, s)); n != 4 {
			t.Fatalf("detail runs after a partial fold = %d, want the 4 of the last day", n)
		}
		after, err := s.statsDataUncached(ctx, from, to)
		if err != nil {
			t.Fatal(err)
		}
		red := func(rows []model.CIRow) (n, r int) {
			for _, row := range rows {
				n++
				if row.Red {
					r++
				}
			}
			return n, r
		}
		bn, br := red(before.CI)
		an, ar := red(after.CI)
		if bn != 12 || an != bn || ar != br {
			t.Errorf("CI-5: runs and red before the fold %d/%d, after %d/%d; want 12 runs both times", bn, br, an, ar)
		}
	})
	t.Run("CI-5_a_failed_fold_rolls_back_completely", func(t *testing.T) {
		for _, trigger := range []string{"BEFORE INSERT ON ci_daily", "BEFORE DELETE ON ci_runs",
			"BEFORE DELETE ON ci_heads"} {
			s, clk := newStore(t)
			seedDays(t, s)
			runs := ciRuns(t, s)
			if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER ci_fold_fail `+trigger+`
				BEGIN SELECT RAISE(ABORT, 'fold refused'); END`); err != nil {
				t.Fatal(err)
			}
			clk.Advance(model.CIDetailRetention + 4*model.Day)
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				return tx.RecordCI(ctx, model.CIObservation{Project: project, TaskID: "a1", PR: 7, Head: "h9",
					Runs: []model.CIRun{ciRun(ciCheck, "h9", model.CIConclusionFailure, clk.Now())}})
			})
			if err == nil {
				t.Fatalf("CI-5: %s: RecordCI with a refused fold returned nil, want an error", trigger)
			}
			if diff := cmp.Diff(runs, ciRuns(t, s)); diff != "" {
				t.Errorf("CI-5: %s: detail rows after a failed fold (-before +after):\n%s", trigger, diff)
			}
			if got := ciDays(t, s); len(got) != 0 {
				t.Errorf("CI-5: %s: daily rows after a failed fold = %+v, want none", trigger, got)
			}
		}
	})
	t.Run("CI-5_a_missing_head_or_check_table_is_an_error", func(t *testing.T) {
		red := ciRun(ciCheck, "h1", model.CIConclusionFailure, t0)
		for _, table := range []string{"ci_heads", "ci_checks"} {
			s, _ := newStore(t)
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				if _, err := tx.tx.ExecContext(ctx, `DROP TABLE `+table); err != nil {
					return err
				}
				return tx.RecordCI(ctx, model.CIObservation{Project: project, PR: 7, Head: "h1",
					Runs: []model.CIRun{red}})
			})
			if err == nil {
				t.Errorf("CI-5: RecordCI without %s returned nil, want an error", table)
			}
		}
	})
	t.Run("CI-5_daily_rows_past_retention_are_deleted", func(t *testing.T) {
		s, clk := newStore(t)
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionFailure, t0))
		clk.Advance(model.CIDetailRetention + 2*model.Day)
		observe(t, s, "h2", ciTitle)
		if len(ciDays(t, s)) != 1 {
			t.Fatal("CI-5: the run was not folded")
		}
		clk.Advance(model.CIRetention)
		if err := s.PruneCI(ctx); err != nil {
			t.Fatal(err)
		}
		if got := ciDays(t, s); len(got) != 0 {
			t.Errorf("CI-5: daily rows past retention = %+v, want none", got)
		}
	})
	t.Run("CI-5_metrics_count_detail_and_daily_runs", func(t *testing.T) {
		s, clk := newStore(t)
		seedDays(t, s)
		count := func() (runs, flakes int) {
			t.Helper()
			d, err := s.MetricsData(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range d.CIRuns {
				runs += c.N
			}
			for _, c := range d.CIFlakes {
				flakes += c.N
			}
			return runs, flakes
		}
		br, bf := count()
		clk.Advance(model.CIDetailRetention + 2*model.Day)
		observe(t, s, "h1", ciTitle)
		ar, af := count()
		if br != 12 || bf != 3 || ar != br || af != bf {
			t.Errorf("CI-5: metrics runs/flakes before the fold %d/%d, after %d/%d; want 12/3 both times", br, bf, ar, af)
		}
	})
	t.Run("CI-5_unreadable_daily_rows_are_an_error", func(t *testing.T) {
		s, clk := newStore(t)
		seedDays(t, s)
		clk.Advance(model.CIDetailRetention + 4*model.Day)
		observe(t, s, "h9", ciTitle)
		if _, err := s.db.ExecContext(ctx, `UPDATE ci_daily SET conclusion = 99`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CIDaily(ctx, project); err == nil {
			t.Error("CI-5: CIDaily over an unknown conclusion code returned nil, want an error")
		}
		if _, err := s.statsDataUncached(ctx, t0.Add(-model.Day), clk.Now()); err == nil {
			t.Error("CI-5: stats over an unknown conclusion code returned nil, want an error")
		}
		if _, err := s.MetricsData(ctx); err == nil {
			t.Error("CI-5: metrics over an unknown conclusion code returned nil, want an error")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CIDaily(ctx, project); err == nil {
			t.Error("CI-5: CIDaily on a closed store returned nil, want an error")
		}
	})
	t.Run("CI-5_an_unreadable_detail_row_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		seedDays(t, s)
		if _, err := s.db.ExecContext(ctx, `UPDATE ci_runs SET reason = 99`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CIRuns(ctx, project); err == nil {
			t.Error("CI-5: CIRuns over an unknown reason code returned nil, want an error")
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE ci_runs SET conclusion = 99`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CIRuns(ctx, project); err == nil {
			t.Error("CI-5: CIRuns over an unknown conclusion code returned nil, want an error")
		}
		if _, err := s.statsDataUncached(ctx, t0.Add(-model.Day), t0.Add(3*model.Day)); err == nil {
			t.Error("CI-5: stats over an unknown conclusion code returned nil, want an error")
		}
	})
	t.Run("CI-5_an_unknown_conclusion_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.RecordCI(ctx, model.CIObservation{Project: project, PR: 1, Head: "h",
				Runs: []model.CIRun{{Check: "c", Conclusion: "neutral", FinishedAt: t0}}})
		})
		if err == nil {
			t.Error("CI-5: RecordCI of an unknown conclusion returned nil, want an error")
		}
	})
}

// legacyCIStore opens a database at the schema before 0088 and fills ci_runs the old way.
func legacyCIStore(t *testing.T, insert func(exec func(q string, args ...any))) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fanin.db")
	old, err := open(ctx, path, clock.NewManual(t0), migrationsBefore(t, ciHeadsMigration))
	if err != nil {
		t.Fatalf("open before the migration: %v", err)
	}
	insert(func(q string, args ...any) {
		if _, err := old.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	})
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

const legacyCIInsert = `INSERT INTO ci_runs (project, task_id, pr, head, check_name, conclusion, reason, branch,
	started_at, finished_at, duration_ns, flake) VALUES (?, ?, ?, ?, ?, ?, ?, 'pr', ?, ?, ?, ?)`

func TestCIMigration(t *testing.T) {
	ctx := context.Background()
	t.Run("CI-5_the_migration_moves_every_run_of_several_heads_per_PR", func(t *testing.T) {
		total := 2*ciMoveBatch + 7
		path := legacyCIStore(t, func(exec func(q string, args ...any)) {
			for i := range total {
				head := fmt.Sprintf("head-%d", i%3)
				pr := 7 + i%2
				check := []string{ciCheck, "lint", "build"}[i%3]
				concl := []model.CIConclusion{model.CIConclusionFailure, model.CIConclusionSuccess,
					model.CIConclusionCancelled}[i%3]
				at := toDB(t0.Add(time.Duration(i) * time.Minute))
				exec(legacyCIInsert, project, "a1", pr, head, check, string(concl), string(model.ClassifyCI(check, concl)),
					at-int64(time.Minute), at, int64(time.Minute), i%5)
			}
		})
		s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
		if err != nil {
			t.Fatalf("open with the migration: %v", err)
		}
		closeOnCleanup(t, s)
		runs := ciRuns(t, s)
		if len(runs) != total {
			t.Fatalf("CI-5: %d runs after the migration, want %d", len(runs), total)
		}
		heads := map[string]bool{}
		for i, r := range runs {
			heads[r.Head] = true
			if want := toDB(t0.Add(time.Duration(i) * time.Minute)); toDB(r.FinishedAt) != want || r.Flake != (i%5 != 0) {
				t.Errorf("CI-5: run %d = %+v, want finish %d and flake %v", i, r, want, i%5 != 0)
				break
			}
		}
		if len(heads) != 3 {
			t.Errorf("CI-5: heads = %v, want 3", heads)
		}
		var legacy int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, ciLegacyTable).
			Scan(&legacy); err != nil {
			t.Fatal(err)
		}
		if legacy != 0 {
			t.Error("CI-5: the legacy table is still there after the migration")
		}
	})
	for name, row := range map[string][2]string{"conclusion": {"neutral", ""}, "reason": {"failure", "weird"}} {
		t.Run("CI-5_a_legacy_row_with_an_unknown_"+name+"_stops_the_open_and_keeps_the_rows", func(t *testing.T) {
			path := legacyCIStore(t, func(exec func(q string, args ...any)) {
				exec(legacyCIInsert, project, "a1", 7, "h1", ciCheck, row[0], row[1], 0, toDB(t0), 0, 0)
			})
			s, err := open(ctx, path, clock.NewManual(t0), migrationFS)
			if err == nil {
				closeOnCleanup(t, s)
				t.Fatalf("CI-5: open over an unknown %s returned nil, want an error", name)
			}
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Errorf("close: %v", err)
				}
			})
			var n int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+ciLegacyTable).Scan(&n); err != nil || n != 1 {
				t.Errorf("CI-5: legacy rows after a failed move = %d, %v; want the one row kept", n, err)
			}
		})
	}
}
