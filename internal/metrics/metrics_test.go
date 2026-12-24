package metrics_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

const (
	projAlpha = "alpha"
	ctPlain   = "text/plain; version=0.0.4; charset=utf-8"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"),
		clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return st
}

func scrape(t *testing.T, src metrics.Source) (int, http.Header, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(src, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Code, rec.Header(), rec.Body.String()
}

func transition(t *testing.T, st *store.Store, fn func(ctx context.Context, tx *store.Tx) error) {
	t.Helper()
	if err := st.Transition(context.Background(), fn); err != nil {
		t.Fatalf("Transition: %v", err)
	}
}

func hasLine(body, line string) bool {
	for _, l := range strings.Split(body, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

// see SCENARIOS BV-1: fanin_build_info carries the build version.
func TestMetricsBuildInfo(t *testing.T) {
	_, _, body := scrape(t, openStore(t))
	for _, want := range []string{"# TYPE fanin_build_info gauge", `fanin_build_info{version="` + version.Version + `",commit="` + version.CommitID() + `"} 1`} {
		if !hasLine(body, want) {
			t.Errorf("metrics lack %q:\n%s", want, body)
		}
	}
}

// TestMetrics covers the Prometheus endpoint (docs/dev/concept.md, Observability).
func TestMetrics(t *testing.T) {
	t.Run("OB-1_endpoint_serves_the_text_format_with_zero_counters", func(t *testing.T) {
		code, hdr, body := scrape(t, openStore(t))
		if code != http.StatusOK || hdr.Get("Content-Type") != ctPlain {
			t.Fatalf("GET /metrics = %d %q, want 200 %q", code, hdr.Get("Content-Type"), ctPlain)
		}
		for _, want := range []string{
			"# TYPE fanin_tasks gauge",
			"# TYPE fanin_runs_started_total counter",
			"# TYPE fanin_nudges_total counter",
			"# TYPE fanin_merges_total counter",
			"# TYPE fanin_adapter_errors_total counter",
			`fanin_nudges_total{project=""} 0`,
			`fanin_adapter_errors_total{adapter="hook",project=""} 0`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("OB-2_store_transitions_raise_their_counters", func(t *testing.T) {
		st := openStore(t)
		transition(t, st, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
				return err
			}
			return tx.CreateTask(ctx, model.Task{ID: "a2", Project: projAlpha, Title: "t", Shape: model.ShapePR})
		})
		_, _, before := scrape(t, st)
		if !hasLine(before, `fanin_tasks{project="alpha",state="queued"} 2`) ||
			!hasLine(before, `fanin_tasks{project="alpha",state="running"} 0`) {
			t.Fatalf("queued tasks not counted:\n%s", before)
		}
		transition(t, st, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "dispatched"); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "a1", Number: 1, Branch: "feat/x",
				State: model.RunStarting}); err != nil {
				return err
			}
			for _, typ := range []model.EventType{model.EventWorkerNudged, model.EventWorkerNudged,
				model.EventMerged, model.EventHookFailed, model.EventNotifyFailed, model.EventPickFallback} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "a1", RunID: "r1"}); err != nil {
					return err
				}
			}
			return nil
		})
		_, _, body := scrape(t, st)
		for _, want := range []string{
			`fanin_tasks{project="alpha",state="queued"} 1`,
			`fanin_tasks{project="alpha",state="running"} 1`,
			`fanin_runs{project="alpha",state="starting"} 1`,
			`fanin_runs_started_total{project="alpha"} 1`,
			`fanin_nudges_total{project="alpha"} 2`,
			`fanin_merges_total{project="alpha"} 1`,
			`fanin_pick_fallbacks_total{project="alpha"} 1`,
			`fanin_adapter_errors_total{adapter="hook",project="alpha"} 1`,
			`fanin_adapter_errors_total{adapter="notify",project="alpha"} 1`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("QL-15_findings_are_counted_by_rule_and_layer", func(t *testing.T) {
		st := openStore(t)
		transition(t, st, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
				return err
			}
			for _, d := range []string{
				`{"rule":"wrap-errors","layer":"check","path":"a.go","severity":"major"}`,
				`{"rule":"wrap-errors","layer":"check","path":"b.go","severity":"minor"}`,
				`{"rule":"new-key","layer":"human","path":"c.go","severity":"minor"}`,
			} {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: projAlpha,
					TaskID: "a1", Detail: d}); err != nil {
					return err
				}
			}
			return nil
		})
		_, _, body := scrape(t, st)
		for _, want := range []string{
			"# TYPE fanin_review_findings_total counter",
			`fanin_review_findings_total{project="alpha",rule="wrap-errors",layer="check"} 2`,
			`fanin_review_findings_total{project="alpha",rule="new-key",layer="human"} 1`,
		} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})

	t.Run("QL-15_unreadable_findings_are_a_500_never_partial_numbers", func(t *testing.T) {
		code, _, body := scrape(t, findingBroken{openStore(t)})
		if code != http.StatusInternalServerError || !strings.Contains(body, errBroken.Error()) {
			t.Errorf("GET /metrics = %d %q, want 500 with the error", code, body)
		}
	})

	t.Run("OB-1_unreadable_store_is_a_500_never_partial_numbers", func(t *testing.T) {
		code, _, body := scrape(t, brokenSource{})
		if code != http.StatusInternalServerError {
			t.Fatalf("GET /metrics = %d, want 500", code)
		}
		if strings.Contains(body, "fanin_tasks") || !strings.Contains(body, errBroken.Error()) {
			t.Errorf("body = %q, want the error and no metrics", body)
		}
	})
}

var errBroken = errors.New("disk gone")

type brokenSource struct{}

func (brokenSource) TaskCounts(context.Context) ([]store.Count, error)  { return nil, errBroken }
func (brokenSource) RunCounts(context.Context) ([]store.Count, error)   { return nil, errBroken }
func (brokenSource) EventCounts(context.Context) ([]store.Count, error) { return nil, errBroken }
func (brokenSource) FindingCounts(context.Context) ([]store.FindingCount, error) {
	return nil, errBroken
}
func (brokenSource) ResourceCounts(context.Context) ([]store.Count, error) { return nil, errBroken }

// resourceBroken reads everything but the open resources.
type resourceBroken struct{ metrics.Source }

func (resourceBroken) ResourceCounts(context.Context) ([]store.Count, error) { return nil, errBroken }

// see SCENARIOS SW-6: fanin_resources_open counts the open resources per kind, a failed read is a 500.
func TestMetricsResources(t *testing.T) {
	t.Run("SW-6_open_resources_per_kind", func(t *testing.T) {
		st := openStore(t)
		for _, r := range []model.Resource{{Kind: model.ResourcePane, Locator: "a", Project: projAlpha},
			{Kind: model.ResourcePane, Locator: "b", Project: "beta"}} {
			if err := st.RegisterResource(context.Background(), r); err != nil {
				t.Fatal(err)
			}
		}
		_, _, body := scrape(t, st)
		for _, want := range []string{"# TYPE fanin_resources_open gauge", `fanin_resources_open{kind="pane"} 2`,
			`fanin_resources_open{kind="worktree"} 0`} {
			if !hasLine(body, want) {
				t.Errorf("metrics lack %q:\n%s", want, body)
			}
		}
	})
	t.Run("SW-6_an_unreadable_resource_count_is_a_500", func(t *testing.T) {
		if code, _, _ := scrape(t, resourceBroken{openStore(t)}); code != http.StatusInternalServerError {
			t.Errorf("GET /metrics = %d, want 500", code)
		}
	})
}

// findingBroken reads everything but the findings.
type findingBroken struct{ metrics.Source }

func (findingBroken) FindingCounts(context.Context) ([]store.FindingCount, error) {
	return nil, errBroken
}

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }

func newGet() *http.Request { return httptest.NewRequest(http.MethodGet, "/metrics", nil) }

// TestMetricsSuppressedSQ22: see SCENARIOS SQ-22. fanin_events_suppressed_total counts the events the store's write
// budget dropped per type, with a zero series for every other observation type.
func TestMetricsSuppressedSQ22(t *testing.T) {
	st := openStore(t)
	const extra = 7
	transition(t, st, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t", Shape: model.ShapePR}); err != nil {
			return err
		}
		for range model.ObservationEventLimit + extra {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventQueueWaiting, Project: projAlpha, TaskID: "t1",
				Detail: "x", Attrs: model.Attrs{model.AttrKind: string(model.AllWaitKinds[0])}}); err != nil {
				return err
			}
		}
		return nil
	})
	rec := httptest.NewRecorder()
	metrics.Handler(st, nil, metrics.WithSuppressed(st.SuppressedCounts)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{"# TYPE fanin_events_suppressed_total counter",
		`fanin_events_suppressed_total{type="queue_waiting"} 7`, `fanin_events_suppressed_total{type="progress"} 0`} {
		if !hasLine(body, want) {
			t.Errorf("metrics lack %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `fanin_events_suppressed_total{type="task_state"}`) {
		t.Error("metrics list task_state as suppressed; want only observation types")
	}
}

// see SCENARIOS OB-27: the size gauges and the row counts per table.
func TestDBSizeMetricsOB27(t *testing.T) {
	st := openStore(t)
	size := store.Size{PageSize: 4096, PageCount: 10, FreelistCount: 3, WALBytes: 777, Rows: map[string]int64{"events": 42, "tasks": 2}}
	rec := httptest.NewRecorder()
	metrics.Handler(st, nil, metrics.WithDBSize(func() (store.Size, bool) { return size, true })).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{"fanin_db_bytes 40960", "fanin_db_wal_bytes 777", "fanin_db_free_bytes 12288",
		`fanin_db_rows{table="events"} 42`, `fanin_db_rows{table="tasks"} 2`} {
		if !hasLine(body, want) {
			t.Errorf("metrics lack %q:\n%s", want, body)
		}
	}
	rec = httptest.NewRecorder()
	metrics.Handler(st, nil, metrics.WithDBSize(func() (store.Size, bool) { return store.Size{}, false })).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if strings.Contains(rec.Body.String(), "fanin_db_bytes") {
		t.Error("metrics show a size before the first sample; want none")
	}
}

// see SCENARIOS MG-48: the counter is there at 0 and counts one per green_discarded event.
func TestMetricsGreenDiscarded(t *testing.T) {
	st := openStore(t)
	transition(t, st, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
	})
	if _, _, body := scrape(t, st); !hasLine(body, `fanin_green_discarded_total{project="alpha"} 0`) {
		t.Errorf("MG-48: metrics lack the counter at 0:\n%s", body)
	}
	transition(t, st, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGreenDiscarded, Project: projAlpha, TaskID: "a1"})
		return err
	})
	if _, _, body := scrape(t, st); !hasLine(body, `fanin_green_discarded_total{project="alpha"} 1`) {
		t.Errorf("MG-48: metrics do not count the event:\n%s", body)
	}
}
