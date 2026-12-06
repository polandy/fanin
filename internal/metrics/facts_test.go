package metrics_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
	"github.com/polandy/fanin/internal/store"
)

type fakeFacts struct {
	data store.MetricsData
	err  error
}

func (f fakeFacts) MetricsData(context.Context) (store.MetricsData, error) { return f.data, f.err }

// bookedRun is the run id bookedTask creates.
const bookedRun = "a1-1"

var t0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func sampleData() store.MetricsData {
	min := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	usd := 1.5
	return store.MetricsData{
		Tasks: []stats.TaskFacts{
			{TaskID: "a1", Project: projAlpha, CreatedAt: min(0), FirstStartedAt: min(10), FirstGatingAt: min(40), FinishedAt: min(70),
				Outcome: stats.OutcomeMerged, Nudges: map[string]int{"review": 2}, FirstReview: model.ReviewReady,
				RealQuestions: 1, ArtefactQuestions: 3},
			{TaskID: "a2", Project: projAlpha, CreatedAt: min(0), Outcome: stats.OutcomeFailed, FirstReview: model.ReviewNotReady},
			{TaskID: "a3", Project: projAlpha, CreatedAt: min(0)},
		},
		Runs: []stats.RunFacts{
			{RunID: "r1", TaskID: "a1", Project: projAlpha, Host: "h1", Model: "claude-opus-5-5", Implementation: 100, Fix: 20,
				Nudge: 5, BillableTokens: 125, USDEq: &usd},
			{RunID: "r2", TaskID: "a2", Project: projAlpha, Host: "h1", BillableTokens: 7},
		},
		Reviews:         []store.Count{{Project: projAlpha, Key: "ready", N: 4}, {Project: projAlpha, Key: "not_ready", N: 1}},
		CIRuns:          []store.Count{{Project: projAlpha, Key: "success", N: 9}, {Project: projAlpha, Key: "failure", N: 2}},
		CIFlakes:        []store.Count{{Project: projAlpha, N: 1}},
		QuestionWaits:   []float64{30, 600},
		Capacity:        map[string]int{"h1": 8, "h2": 0},
		SlotsBusy:       map[string]int{"h1": 3},
		SlotBusySeconds: map[string]int64{"h1": 3600},
		OldestQueued:    min(5),
		RollupAt:        min(80),
	}
}

func scrapeFacts(t *testing.T, src fakeFacts) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(openStore(t), nil, metrics.WithFacts(src)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Code, rec.Body.String()
}

// TestMetricsFacts covers the derived series of the Prometheus endpoint (metrics M09).
func TestMetricsFacts(t *testing.T) {
	code, body := scrapeFacts(t, fakeFacts{data: sampleData()})
	if code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want 200:\n%s", code, body)
	}

	t.Run("OB-22_series_carry_the_derived_numbers", func(t *testing.T) {
		for _, want := range []string{
			"# TYPE fanin_task_cycle_duration_seconds histogram",
			`fanin_task_cycle_duration_seconds_bucket{project="alpha",le="3600"} 1`,
			`fanin_task_cycle_duration_seconds_bucket{project="alpha",le="1800"} 0`,
			`fanin_task_cycle_duration_seconds_bucket{project="alpha",le="+Inf"} 1`,
			`fanin_task_cycle_duration_seconds_sum{project="alpha"} 3600`,
			`fanin_task_cycle_duration_seconds_count{project="alpha"} 1`,
			`fanin_task_stage_duration_seconds_bucket{stage="queue",le="900"} 1`,
			`fanin_task_stage_duration_seconds_count{stage="implementation"} 1`,
			`fanin_task_stage_duration_seconds_sum{stage="gate"} 1800`,
			`fanin_tasks_finished_total{project="alpha",outcome="merged"} 1`,
			`fanin_tasks_finished_total{project="alpha",outcome="failed"} 1`,
			`fanin_tasks_finished_total{project="alpha",outcome="canceled"} 0`,
			`fanin_reviews_total{project="alpha",verdict="ready"} 4`,
			`fanin_reviews_total{project="alpha",verdict="failed"} 0`,
			`fanin_first_reviews_total{verdict="ready"} 1`,
			`fanin_first_reviews_total{verdict="not_ready"} 1`,
			`fanin_ci_runs_total{project="alpha",conclusion="success"} 9`,
			`fanin_ci_runs_total{project="alpha",conclusion="cancelled"} 0`,
			`fanin_ci_flakes_total{project="alpha"} 1`,
			`fanin_reverts_total{project="alpha"} 0`,
			`fanin_nudges_by_kind_total{kind="review"} 2`,
			`fanin_owner_questions_total{kind="real"} 1`,
			`fanin_owner_questions_total{kind="artefact"} 3`,
			`fanin_owner_question_wait_seconds_bucket{le="60"} 1`,
			`fanin_owner_question_wait_seconds_bucket{le="900"} 2`,
			`fanin_owner_question_wait_seconds_sum 630`,
			`fanin_billable_tokens_total{project="alpha",phase="implementation"} 100`,
			`fanin_billable_tokens_total{project="alpha",phase="fix"} 20`,
			`fanin_model_billable_tokens_total{model="claude-opus-5-5"} 125`,
			`fanin_model_billable_tokens_total{model="unknown"} 7`,
			`fanin_cost_usd_total{project="alpha"} 1.5`,
			`fanin_slots_busy{host="h1"} 3`,
			`fanin_slots_capacity{host="h1"} 8`,
			`fanin_slots_capacity{host="h2"} 0`,
			`fanin_slot_busy_seconds_total{host="h1"} 3600`,
			`fanin_last_merge_timestamp_seconds{project="alpha"} ` + itoa(t0.Add(70*time.Minute).Unix()),
			`fanin_oldest_queued_task_timestamp_seconds ` + itoa(t0.Add(5*time.Minute).Unix()),
			`fanin_oldest_gate_episode_timestamp_seconds 0`,
			`fanin_stats_rollup_last_success_timestamp_seconds ` + itoa(t0.Add(80*time.Minute).Unix()),
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("OB-22_labels_stay_low_cardinality", func(t *testing.T) {
		for _, banned := range regexp.MustCompile(`\b(task_id|run_id|pr|branch|head)=`).FindAllString(body, -1) {
			t.Errorf("a series carries the high-cardinality label %q", banned)
		}
		for _, line := range strings.Split(body, "\n") {
			for _, id := range []string{"a1", "a2", "r1", "r2"} {
				if !strings.HasPrefix(line, "#") && strings.Contains(line, `"`+id+`"`) {
					t.Errorf("line %q names the task or run %s", line, id)
				}
			}
		}
	})

	t.Run("OB-22_every_new_series_is_typed_and_unit_named", func(t *testing.T) {
		for _, m := range []string{"fanin_task_cycle_duration_seconds", "fanin_cost_usd_total", "fanin_slots_busy"} {
			if !strings.Contains(body, "# HELP "+m+" ") || !strings.Contains(body, "# TYPE "+m+" ") {
				t.Errorf("metric %s lacks HELP or TYPE", m)
			}
		}
	})

	t.Run("OB-22_without_data_the_series_exist_at_zero", func(t *testing.T) {
		_, empty := scrapeFacts(t, fakeFacts{})
		for _, want := range []string{
			`fanin_task_cycle_duration_seconds_count{project=""} 0`,
			`fanin_tasks_finished_total{project="",outcome="merged"} 0`,
			`fanin_cost_usd_total{project=""} 0`,
			`fanin_owner_question_wait_seconds_count 0`,
		} {
			if !hasLine(empty, want) {
				t.Errorf("empty metrics lack %q", want)
			}
		}
	})

	t.Run("OB-22_unreadable_facts_are_a_500_never_partial_numbers", func(t *testing.T) {
		code, body := scrapeFacts(t, fakeFacts{err: errors.New("disk gone")})
		if code != http.StatusInternalServerError || !strings.Contains(body, "disk gone") {
			t.Errorf("GET /metrics = %d %q, want 500 with the cause", code, body)
		}
	})
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// TestMetricsGate covers the switch of the endpoint (metrics M09).
func TestMetricsGate(t *testing.T) {
	serve := func(on bool) *httptest.ResponseRecorder {
		h := metrics.Gate(func() bool { return on }, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("fanin_tasks 1\n"))
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		return rec
	}
	t.Run("OB-21_switched_off_answers_404_without_a_body_of_metrics", func(t *testing.T) {
		rec := serve(false)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "fanin_") {
			t.Errorf("GET /metrics = %d %q, want 404 without metrics", rec.Code, rec.Body.String())
		}
	})
	t.Run("OB-21_switched_on_serves_the_handler", func(t *testing.T) {
		if rec := serve(true); rec.Code != http.StatusOK || rec.Body.String() != "fanin_tasks 1\n" {
			t.Errorf("GET /metrics = %d %q, want the handler's body", rec.Code, rec.Body.String())
		}
	})
}

// bookedTask books one merged task with a review, a nudge, a real question answered after 10 minutes, a run and
// ledger rows, then brings the facts up to date.
func bookedTask(t *testing.T, st *store.Store, clk *clock.Manual) {
	t.Helper()
	ctx := context.Background()
	step := func(d time.Duration, fn func(ctx context.Context, tx *store.Tx) error) {
		clk.Advance(d)
		transition(t, st, fn)
	}
	step(0, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "t", Shape: model.ShapePR})
	})
	step(time.Minute, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: bookedRun, TaskID: "a1", Number: 1, Worker: model.Worker{Host: "h1"}})
	})
	event := func(typ model.EventType, attrs model.Attrs) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "a1", RunID: bookedRun, Attrs: attrs})
			return err
		}
	}
	step(time.Minute, event(model.EventWorkerNudged, model.Attrs{model.AttrKind: string(model.AllNudgeKinds[0])}))
	step(time.Minute, event(model.EventQuestionAsked, model.Attrs{model.AttrKind: string(model.QuestionReal)}))
	step(10*time.Minute, event(model.EventQuestionAnswered, model.Attrs{model.AttrKind: string(model.QuestionReal),
		model.AttrAnsweredBy: string(model.AnswererOwner)}))
	step(time.Minute, event(model.EventReviewResult, model.Attrs{model.AttrVerdict: string(model.ReviewReady), model.AttrRound: "1"}))
	step(time.Minute, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.AddTokenUsage(ctx, model.TokenUsage{Project: projAlpha, TaskID: "a1", RunID: bookedRun, Model: "m",
			Phase: model.PhaseImplementation, Label: "impl", TokenCount: model.TokenCount{Input: 100}}); err != nil {
			return err
		}
		if err := event(model.EventMerged, nil)(ctx, tx); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a1", model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a1", model.TaskDone, "")
	})
	if _, err := st.UpdateStats(ctx); err != nil {
		t.Fatalf("UpdateStats: %v", err)
	}
}

// TestMetricsFactsRestart covers the counters surviving a restart (metrics M09).
func TestMetricsFactsRestart(t *testing.T) {
	t.Run("OB-23_counters_are_the_same_after_a_restart", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "fanin.db")
		clk := clock.NewManual(t0)
		ctx := context.Background()
		st, err := store.Open(ctx, path, clk)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		bookedTask(t, st, clk)
		render := func(st *store.Store) string {
			rec := httptest.NewRecorder()
			metrics.Handler(st, nil, metrics.WithFacts(st)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /metrics = %d %s", rec.Code, rec.Body.String())
			}
			return rec.Body.String()
		}
		before := render(st)
		for _, want := range []string{
			`fanin_tasks_finished_total{project="alpha",outcome="merged"} 1`,
			`fanin_reviews_total{project="alpha",verdict="ready"} 1`,
			`fanin_first_reviews_total{verdict="ready"} 1`,
			`fanin_nudges_by_kind_total{kind="` + string(model.AllNudgeKinds[0]) + `"} 1`,
			`fanin_owner_questions_total{kind="real"} 1`,
			`fanin_owner_question_wait_seconds_sum 600`,
			`fanin_billable_tokens_total{project="alpha",phase="implementation"} 100`,
			`fanin_model_billable_tokens_total{model="m"} 100`,
			`fanin_task_cycle_duration_seconds_count{project="alpha"} 1`,
		} {
			if !hasLine(before, want) {
				t.Errorf("metrics lack %q:\n%s", want, before)
			}
		}
		if err := st.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		st, err = store.Open(ctx, path, clk)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		t.Cleanup(func() {
			if err := st.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		if after := render(st); after != before {
			t.Errorf("metrics changed over a restart:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
}
