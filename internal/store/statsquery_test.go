package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
)

// lastTask is the task that finished exactly at the end of the window.
const lastTask = "at-to"

// TestStatsDataWindowSF18: see SCENARIOS SF-18. The window is (from, to]: rows at from belong to the window before,
// rows at to are in; PR checks only, ledger rows priced or not.
func TestStatsDataWindowSF18(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	from, to := t0, t0.Add(time.Hour)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for id, at := range map[string]time.Time{"at-from": from, lastTask: to, "after": to.Add(time.Nanosecond)} {
		exec(`INSERT INTO task_facts (task_id, project, created_at, first_started_at, first_gating_at, finished_at,
			outcome, runs, nudges, reviews, first_review, real_questions, artefact_questions, owner_wait_seconds,
			red_gates, billable_tokens, nudge_tokens, usd_eq, zero_touch, legacy, facts_version)
			VALUES (?, 'p', 0, 0, 0, ?, 'merged', 1, '{}', 0, '', 0, 0, 0, 0, 0, 0, NULL, 1, 0, 3)`, id, toDB(at))
	}
	for i, at := range []time.Time{from, to} {
		exec(`INSERT INTO token_usage (id, project, task_id, run_id, shape, model, phase, label, input_tokens,
			cache_creation_tokens, cache_read_tokens, output_tokens, missing, at, usd_eq)
			VALUES (?, 'p', 'at-to', 'r1', 'pr', ?, 'implementation', ?, 100, 0, 0, 10, 0, ?, ?)`, i+1, usageModelB, at.String(), toDB(at),
			[]any{nil, 0.25}[i])
	}
	for i, row := range []struct {
		branch     model.CIBranch
		conclusion model.CIConclusion
		at         time.Time
	}{
		{model.CIBranchPR, model.CIConclusionFailure, to},
		{model.CIBranchPR, model.CIConclusionSuccess, from},
		{model.CIBranchMain, model.CIConclusionFailure, to},
	} {
		exec(`INSERT INTO ci_runs (project, task_id, pr, head, check_name, conclusion, reason, branch, started_at,
			finished_at, duration_ns) VALUES ('p', 'at-to', 1, ?, 'ci', ?, '', ?, 0, ?, 0)`,
			string(rune('a'+i)), string(row.conclusion), string(row.branch), toDB(row.at))
	}
	exec(`INSERT INTO slot_hourly (hour, host, busy_seconds, available_seconds, unreachable_seconds)
		VALUES (?, 'nuc', 60, 3600, 0)`, toDB(from.Truncate(time.Hour)))

	d, err := s.StatsData(ctx, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Tasks) != 1 || d.Tasks[0].TaskID != lastTask || d.Tasks[0].Outcome != stats.OutcomeMerged {
		t.Errorf("tasks = %+v; want only the one finished at to", d.Tasks)
	}
	quarter := 0.25
	want := []stats.TokenRow{{TaskID: lastTask, Project: "p", Model: usageModelB, At: to,
		Billable: model.TokenCount{Input: 100, Output: 10}.Billable(), USD: &quarter}}
	if diff := cmp.Diff(want, d.Tokens); diff != "" {
		t.Errorf("ledger rows (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]stats.CIRow{{TaskID: lastTask, Project: "p", At: to, Red: true}}, d.CI); diff != "" {
		t.Errorf("CI rows (-want +got):\n%s", diff)
	}
	if len(d.Slots) != 1 || d.Slots[0].Busy != 60 {
		t.Errorf("slot hours = %+v; want the one hour", d.Slots)
	}
}

// TestStatsWatermarkSF23: see SCENARIOS SF-23. The health route reads the facts watermark against the event log.
func TestStatsWatermarkSF23(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	if _, err := s.db.ExecContext(ctx, `UPDATE stats_state SET last_seq = 4, facts_version = 3, compacted_to = ?,
		slot_horizon = ?`, toDB(t0), toDB(t0.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	w, err := s.StatsWatermark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := stats.Watermark{LastSeq: 4, FactsVersion: 3, CompactedTo: t0, SlotHorizon: t0.Add(time.Hour)}
	if diff := cmp.Diff(want, w); diff != "" {
		t.Errorf("watermark (-want +got):\n%s", diff)
	}
}

// TestStatsDataUnreadableSF19: see SCENARIOS SF-19. A table the queries cannot read is an error naming it, never
// empty data.
func TestStatsDataUnreadableSF19(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ drop, want string }{
		{"task_facts", "task facts"},
		{statsLedgerTable, "token ledger"},
		{"ci_runs", "CI runs"},
		{"slot_hourly", "slot"},
		{"stats_state", "watermark"},
	} {
		t.Run(tc.drop, func(t *testing.T) {
			s, _ := newStore(t)
			if _, err := s.db.ExecContext(ctx, `DROP TABLE `+tc.drop); err != nil {
				t.Fatal(err)
			}
			_, err := s.StatsData(ctx, t0, t0.Add(time.Hour))
			if tc.drop == "stats_state" {
				_, err = s.StatsWatermark(ctx)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("read without %s = %v; want an error naming the %s", tc.drop, err, tc.want)
			}
		})
	}
}

// TestStatsDataInterventionsOA52 covers SCENARIOS OA-52: StatsData reads the owner_intervened events of the window.
func TestStatsDataInterventionsOA52(t *testing.T) {
	ctx := context.Background()
	s, clk := newStore(t)
	createTasks(t, s, "t1")
	for _, kind := range []string{model.InterventionTaskResume, model.InterventionHoldAdd} {
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: project, TaskID: "t1",
				Attrs: model.Attrs{model.AttrKind: kind}})
			return err
		})
	}
	got, err := s.StatsData(ctx, t0.Add(time.Minute), t0.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := []stats.InterventionRow{{TaskID: "t1", Project: project, Kind: model.InterventionHoldAdd, At: t0.Add(2 * time.Minute)}}
	if d := cmp.Diff(want, got.Interventions); d != "" {
		t.Errorf("interventions (-want +got):\n%s", d)
	}
}
