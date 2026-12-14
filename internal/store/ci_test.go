package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const (
	ciTitle        = "feat: x"
	ciCheck        = "unit-tests"
	ciRunsTable    = "ci_runs"
	ciRevertsTable = "ci_reverts"
	ciRevertTitle  = "Revert \"feat: x (#3)\""
)

func ciRun(check, head string, c model.CIConclusion, finished time.Time) model.CIRun {
	return model.CIRun{Check: check, Head: head, Conclusion: c, Reason: model.ClassifyCI(check, c),
		Branch: model.CIBranchPR, StartedAt: finished.Add(-time.Minute), FinishedAt: finished, Duration: time.Minute}
}

func observe(t *testing.T, s *Store, head, title string, runs ...model.CIRun) {
	t.Helper()
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.RecordCI(ctx, model.CIObservation{Project: project, TaskID: "a1", PR: 7, Head: head, Title: title,
			Runs: runs})
	})
}

func ciRuns(t *testing.T, s *Store) []model.CIRun {
	t.Helper()
	runs, err := s.CIRuns(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func TestCIRunsStoredOnce(t *testing.T) {
	t.Run("CI-1_a_run_is_stored_once", func(t *testing.T) {
		s, _ := newStore(t)
		red := ciRun(ciCheck, "h1", model.CIConclusionFailure, t0)
		observe(t, s, "h1", ciTitle, red)
		observe(t, s, "h1", ciTitle, red)
		got := ciRuns(t, s)
		if len(got) != 1 {
			t.Fatalf("CI-1: a re-read of the same run stored %d rows, want 1: %+v", len(got), got)
		}
		want := red
		want.Project, want.TaskID, want.PR = project, "a1", 7
		got[0].ID = 0
		if diff := cmp.Diff(want, got[0]); diff != "" {
			t.Errorf("CI-1: stored run (-want +got):\n%s", diff)
		}
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionFailure, t0.Add(time.Hour)))
		if n := len(ciRuns(t, s)); n != 2 {
			t.Errorf("CI-1: a re-run of the check stored %d rows in all, want 2", n)
		}
	})
}

func TestCIFlake(t *testing.T) {
	t.Run("CI-3_green_after_red_on_one_head_is_a_flake", func(t *testing.T) {
		s, _ := newStore(t)
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionFailure, t0))
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionSuccess, t0.Add(time.Hour)))
		observe(t, s, "h2", ciTitle, ciRun(ciCheck, "h2", model.CIConclusionFailure, t0.Add(2*time.Hour)))
		observe(t, s, "h3", ciTitle, ciRun(ciCheck, "h3", model.CIConclusionSuccess, t0.Add(3*time.Hour)))
		observe(t, s, "h1", ciTitle, ciRun("lint", "h1", model.CIConclusionSuccess, t0.Add(4*time.Hour)))
		flakes := map[string]bool{}
		for _, r := range ciRuns(t, s) {
			if r.Flake {
				flakes[r.Head+"/"+r.Check] = true
			}
		}
		if diff := cmp.Diff(map[string]bool{"h1/unit-tests": true}, flakes); diff != "" {
			t.Errorf("CI-3: flakes (-want +got):\n%s", diff)
		}
	})
}

func TestCIRevert(t *testing.T) {
	t.Run("CI-4_a_revert_PR_is_tied_to_its_merge_within_the_window", func(t *testing.T) {
		s, clk := newStore(t)
		createTasks(t, s, "a1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: project, TaskID: "a1",
				Detail: "merged #270"})
			return err
		})
		clk.Advance(2 * time.Hour)
		observe(t, s, "h1", `Revert "feat: x (#270)"`)
		observe(t, s, "h1", `Revert "feat: x (#270)"`)
		got, err := s.CIReverts(context.Background(), project)
		if err != nil {
			t.Fatal(err)
		}
		want := []model.CIRevert{{Project: project, PR: 7, TaskID: "a1", RevertedPR: 270, RevertedTask: "a1",
			MergedAt: t0, SeenAt: t0.Add(2 * time.Hour)}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("CI-4: reverts (-want +got):\n%s", diff)
		}

		clk.Advance(48 * time.Hour)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.RecordCI(ctx, model.CIObservation{Project: project, TaskID: "a1", PR: 8, Head: "h2",
				Title: `Revert "feat: x (#270)"`})
		})
		if got, _ = s.CIReverts(context.Background(), project); len(got) != 1 {
			t.Errorf("CI-4: a revert 50 h after the merge was stored: %+v", got)
		}
	})
}

func TestCIRetention(t *testing.T) {
	t.Run("CI-5_PruneCI_deletes_rows_past_retention", func(t *testing.T) {
		s, clk := newStore(t)
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionFailure, t0))
		clk.Advance(model.CIRetention + time.Hour)
		observe(t, s, "h2", "feat: y", ciRun(ciCheck, "h2", model.CIConclusionSuccess, clk.Now()))
		if got := ciRuns(t, s); len(got) != 2 {
			t.Fatalf("CI-5: RecordCI pruned: runs = %+v, want both until the retention pass", got)
		}
		if err := s.PruneCI(context.Background()); err != nil {
			t.Fatal(err)
		}
		got := ciRuns(t, s)
		if len(got) != 1 || got[0].Head != "h2" {
			t.Errorf("CI-5: runs after retention = %+v, want only head h2", got)
		}
	})
	t.Run("CI-5_PruneCI_deletes_old_reverts", func(t *testing.T) {
		s, clk := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.tx.ExecContext(ctx, `INSERT INTO ci_reverts (project, pr, task_id, reverted_pr, reverted_task,
				merged_at, seen_at) VALUES (?, 9, 'a1', 3, 'a0', 1, ?)`, project, toDB(t0))
			return err
		})
		clk.Advance(model.CIRetention + time.Hour)
		if err := s.PruneCI(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got, err := s.CIReverts(context.Background(), project); err != nil || len(got) != 0 {
			t.Errorf("CI-5: reverts after retention = %+v, %v; want none", got, err)
		}
	})
	t.Run("CI-5_PruneCI_failure_is_an_error", func(t *testing.T) {
		for _, table := range []string{ciRunsTable, ciRevertsTable} {
			s, _ := newStore(t)
			if _, err := s.db.Exec(`DROP TABLE ` + table); err != nil {
				t.Fatal(err)
			}
			if err := s.PruneCI(context.Background()); err == nil {
				t.Errorf("CI-5: PruneCI without %s returned nil, want an error", table)
			}
		}
	})
}

func TestCIRecordOnce(t *testing.T) {
	obsOf := func(title string, runs ...model.CIRun) model.CIObservation {
		return model.CIObservation{Project: project, TaskID: "a1", PR: 7, Head: "h1", Title: title, Runs: runs}
	}
	t.Run("CI-1_the_same_observation_twice_writes_nothing_the_second_time", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		obs := obsOf(ciTitle, ciRun(ciCheck, "h1", model.CIConclusionFailure, t0))
		if p, err := s.CIPending(ctx, obs); err != nil || !p {
			t.Fatalf("CI-1: CIPending on a new run = %v, %v; want true", p, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.RecordCI(ctx, obs) })
		before := s.WriteCount()
		if p, err := s.CIPending(ctx, obs); err != nil || p {
			t.Errorf("CI-1: CIPending on a stored run = %v, %v; want false", p, err)
		}
		if s.WriteCount() != before {
			t.Errorf("CI-1: CIPending committed a write")
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.RecordCI(ctx, obs) })
		var id int64
		if err := s.db.QueryRow(`SELECT MAX(id) FROM ci_runs`).Scan(&id); err != nil || id != 1 {
			t.Errorf("CI-1: highest ci_runs id = %d, %v; want 1 (no ignored insert burned an id)", id, err)
		}
	})
	t.Run("CI-1_a_new_check_on_a_known_head_is_pending_and_a_re_run_is_stored", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		red := ciRun(ciCheck, "h1", model.CIConclusionFailure, t0)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.RecordCI(ctx, obsOf(ciTitle, red)) })
		other := ciRun("lint", "h1", model.CIConclusionSuccess, t0)
		green := ciRun(ciCheck, "h1", model.CIConclusionSuccess, t0.Add(time.Hour))
		for name, run := range map[string]model.CIRun{"new check": other, "re-run": green} {
			obs := obsOf(ciTitle, red, run)
			if p, err := s.CIPending(ctx, obs); err != nil || !p {
				t.Errorf("CI-1: %s: CIPending = %v, %v; want true", name, p, err)
			}
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.RecordCI(ctx, obs) })
		}
		got := ciRuns(t, s)
		if len(got) != 3 {
			t.Fatalf("CI-1: runs = %+v, want 3", got)
		}
		flakes := 0
		for _, r := range got {
			if r.Flake {
				flakes++
			}
		}
		if flakes != 1 {
			t.Errorf("CI-3: flake marks = %d, want 1 (the green re-run)", flakes)
		}
	})
	t.Run("CI-4_a_stored_revert_is_not_pending_again", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Project: project, TaskID: "a0", Type: model.EventMerged, Detail: "merged #3"})
			return err
		})
		obs := obsOf(ciRevertTitle)
		if p, err := s.CIPending(ctx, obs); err != nil || !p {
			t.Fatalf("CI-4: CIPending on a new revert = %v, %v; want true", p, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.RecordCI(ctx, obs) })
		if p, err := s.CIPending(ctx, obs); err != nil || p {
			t.Errorf("CI-4: CIPending on a stored revert = %v, %v; want false", p, err)
		}
		if p, err := s.CIPending(ctx, obsOf("Revert \"feat: x (#99)\"")); err != nil || p {
			t.Errorf("CI-4: CIPending on a revert with no merge = %v, %v; want false", p, err)
		}
	})
	t.Run("CI-5_CIPending_refuses_an_invalid_observation_and_reports_read_failures", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		if _, err := s.CIPending(ctx, model.CIObservation{PR: 1}); !errors.Is(err, ErrInvalid) {
			t.Errorf("CI-5: err = %v, want ErrInvalid", err)
		}
		for _, tc := range []struct{ drop, title string }{{ciRunsTable, ciTitle}, {ciRevertsTable, ciRevertTitle}} {
			s, _ := newStore(t)
			if _, err := s.db.Exec(`DROP TABLE ` + tc.drop); err != nil {
				t.Fatal(err)
			}
			if _, err := s.CIPending(ctx, obsOf(tc.title)); err == nil {
				t.Errorf("CI-5: CIPending without %s returned nil, want an error", tc.drop)
			}
		}
	})
}

func TestCIInvalid(t *testing.T) {
	t.Run("CI-5_an_observation_without_project_or_head_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		for name, obs := range map[string]model.CIObservation{
			"observation without project": {PR: 1, Head: "h", Runs: []model.CIRun{{Check: "c"}}},
			"observation without head":    {Project: project, PR: 1, Runs: []model.CIRun{{Check: "c"}}},
		} {
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error { return tx.RecordCI(ctx, obs) })
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("CI-5: %s: err = %v, want ErrInvalid", name, err)
			}
		}
	})
}

func TestCIStoreFailures(t *testing.T) {
	t.Run("CI-5_an_unreadable_table_is_an_error_and_rolls_back", func(t *testing.T) {
		red := ciRun(ciCheck, "h1", model.CIConclusionFailure, t0)
		green := ciRun(ciCheck, "h1", model.CIConclusionSuccess, t0.Add(time.Hour))
		for _, tc := range []struct {
			name, drop string
			runs       []model.CIRun
			title      string
		}{
			{"runs", ciRunsTable, nil, ciTitle},
			{"reverts", ciRevertsTable, nil, ciRevertTitle},
			{"insert", ciRunsTable, []model.CIRun{red}, ciTitle},
			{"flake", ciRunsTable, []model.CIRun{green}, ciTitle},
			{"revert-lookup", "events", nil, ciRevertTitle},
		} {
			s, _ := newStore(t)
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				if _, err := tx.tx.ExecContext(ctx, `DROP TABLE `+tc.drop); err != nil {
					return err
				}
				return tx.RecordCI(ctx, model.CIObservation{Project: project, PR: 7, Head: "h1", Title: tc.title, Runs: tc.runs})
			})
			if err == nil {
				t.Errorf("CI-5: %s: RecordCI on a missing %s table returned nil, want an error", tc.name, tc.drop)
			}
		}
	})
	t.Run("CI-5_a_run_without_check_or_finish_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.RecordCI(ctx, model.CIObservation{Project: project, PR: 1, Head: "h", Runs: []model.CIRun{{Check: "c"}}})
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("CI-5: err = %v, want ErrInvalid", err)
		}
	})
	t.Run("CI-1_a_cancelled_run_is_stored_without_a_flake_mark", func(t *testing.T) {
		s, _ := newStore(t)
		observe(t, s, "h1", ciTitle, ciRun(ciCheck, "h1", model.CIConclusionCancelled, t0))
		if got := ciRuns(t, s); len(got) != 1 || got[0].Flake {
			t.Errorf("CI-1: cancelled run rows = %+v, want one without a flake mark", got)
		}
	})
	t.Run("CI-5_a_closed_store_fails_the_reads", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CIRuns(context.Background(), project); err == nil {
			t.Error("CI-5: CIRuns on a closed store returned nil, want an error")
		}
		if _, err := s.CIReverts(context.Background(), project); err == nil {
			t.Error("CI-5: CIReverts on a closed store returned nil, want an error")
		}
	})
}
