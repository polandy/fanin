// Package metrics serves the Prometheus text format (concept: observability). Every number is counted from the
// store at scrape time, so a restart loses nothing and a transition raises its counter in the same commit.
package metrics

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/version"
)

// ContentType is the Prometheus text exposition format.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// Adapter names label fanin_adapter_errors_total.
const (
	AdapterHook   = "hook"
	AdapterNotify = "notify"
)

// ReconcileReasons are the reason labels of fanin_reconcile_loops_total.
var ReconcileReasons = []string{"unwatched", "no_timers", "no_gate"}

// Source is what a scrape reads: the store, or a fake in tests.
type Source interface {
	TaskCounts(ctx context.Context) ([]store.Count, error)
	RunCounts(ctx context.Context) ([]store.Count, error)
	EventCounts(ctx context.Context) ([]store.Count, error)
	FindingCounts(ctx context.Context) ([]store.FindingCount, error)
	ResourceCounts(ctx context.Context) ([]store.Count, error)
}

// counters are the event-derived counters: metric name, help, and the event type it counts.
var counters = []struct {
	name, help string
	event      model.EventType
	adapter    string
}{
	{"fanin_runs_started_total", "Runs started.", model.EventRunStarted, ""},
	{"fanin_nudges_total", "Nudges sent to workers.", model.EventWorkerNudged, ""},
	{"fanin_reconcile_repairs_total", "Repairs of the reconciliation pass.", model.EventReconciled, ""},
	{"fanin_late_reports_total", "Results reported after their run was timed out or handed over.", model.EventLateResult, ""},
	{"fanin_pick_fallbacks_total", "Picks the model made because the todo file did not parse.", model.EventPickFallback, ""},
	{"fanin_merges_total", "PRs merged.", model.EventMerged, ""},
	{"fanin_green_discarded_total", "Green CI results thrown away because a caught-up PR had to catch up again.", model.EventGreenDiscarded, ""},
	{"fanin_adapter_errors_total", "Failed calls of an adapter.", model.EventHookFailed, AdapterHook},
	{"fanin_adapter_errors_total", "Failed calls of an adapter.", model.EventNotifyFailed, AdapterNotify},
}

// Handler serves GET /metrics. A store that cannot be read is a 500 with the cause, never partial numbers.
func Handler(src Source, log *slog.Logger, opts ...Option) http.Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := Write(r.Context(), &buf, src, opts...); err != nil {
			log.ErrorContext(r.Context(), "metrics: scrape failed", "err", err)
			http.Error(w, "metrics: the store could not be read: "+err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", ContentType)
		_, _ = w.Write(buf.Bytes())
	})
}

// Gate serves h while enabled answers true and a 404 otherwise, so a switched-off endpoint looks absent.
func Gate(enabled func() bool, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !enabled() {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// Write renders every metric to w.
func Write(ctx context.Context, w *bytes.Buffer, src Source, opts ...Option) error {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	tasks, err := src.TaskCounts(ctx)
	if err != nil {
		return fmt.Errorf("metrics: tasks: %w", err)
	}
	runs, err := src.RunCounts(ctx)
	if err != nil {
		return fmt.Errorf("metrics: runs: %w", err)
	}
	events, err := src.EventCounts(ctx)
	if err != nil {
		return fmt.Errorf("metrics: events: %w", err)
	}
	findings, err := src.FindingCounts(ctx)
	if err != nil {
		return fmt.Errorf("metrics: review findings: %w", err)
	}
	resources, err := src.ResourceCounts(ctx)
	if err != nil {
		return fmt.Errorf("metrics: open resources: %w", err)
	}
	fmt.Fprintf(w, "# HELP fanin_build_info Build version and commit of the running fanind.\n# TYPE fanin_build_info gauge\n"+
		"fanin_build_info{version=%q,commit=%q} 1\n", version.Version, version.CommitID())
	projects := projectsOf(tasks, runs, events)
	var states []string
	for _, s := range model.AllTaskStates {
		states = append(states, string(s))
	}
	gauge(w, "fanin_tasks", "Tasks per project and state.", projects, states, tasks)
	states = states[:0]
	for _, s := range model.AllRunStates {
		states = append(states, string(s))
	}
	gauge(w, "fanin_runs", "Runs per project and state.", projects, states, runs)
	seen := map[string]bool{}
	for _, c := range counters {
		if !seen[c.name] {
			seen[c.name] = true
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", c.name, c.help, c.name)
		}
		for _, p := range projects {
			label := fmt.Sprintf("project=%q", p)
			if c.adapter != "" {
				label = fmt.Sprintf("adapter=%q,%s", c.adapter, label)
			}
			fmt.Fprintf(w, "%s{%s} %d\n", c.name, label, lookup(events, p, string(c.event)))
		}
	}
	fmt.Fprint(w, "# HELP fanin_review_findings_total Findings of posted reviews per rule and layer.\n"+
		"# TYPE fanin_review_findings_total counter\n")
	for _, f := range findings {
		fmt.Fprintf(w, "fanin_review_findings_total{project=%q,rule=%q,layer=%q} %d\n", f.Project, f.Rule, f.Layer, f.N)
	}
	fmt.Fprint(w, "# HELP fanin_resources_open Resources fanin created and has not released, per kind.\n"+
		"# TYPE fanin_resources_open gauge\n")
	for _, k := range model.AllResourceKinds {
		n := 0
		for _, c := range resources {
			if c.Key == string(k) {
				n += c.N
			}
		}
		fmt.Fprintf(w, "fanin_resources_open{kind=%q} %d\n", k, n)
	}
	loopGauge(w, "fanin_tasks_without_driver", "Open tasks the last reconciliation pass found without a driver.", int64(o.loop.NoDriver()))
	loopGauge(w, "fanin_oldest_gate_episode_seconds", "Age of the oldest open gate episode.", o.age())
	loopGauge(w, "fanin_stalled_projects", "Projects with ready tasks, no worker and no event for loop_stall_after.", int64(o.loop.Stalled()))
	fmt.Fprintf(w, "# HELP fanin_model_quota_limited_total Model quota backoffs opened on a usage-limit notice.\n"+
		"# TYPE fanin_model_quota_limited_total counter\nfanin_model_quota_limited_total %d\n", o.loop.QuotaLimits())
	fmt.Fprintf(w, "# HELP fanin_model_quota_warning_total Usage windows past their warn_pct, once per window.\n"+
		"# TYPE fanin_model_quota_warning_total counter\nfanin_model_quota_warning_total %d\n", o.loop.QuotaWarnings())
	fmt.Fprint(w, "# HELP fanin_token_over_budget_total Runs past a multiple of the measured token budget, once per run and level.\n"+
		"# TYPE fanin_token_over_budget_total counter\n")
	for _, level := range model.AllBudgetLevels {
		fmt.Fprintf(w, "fanin_token_over_budget_total{level=%q} %d\n", level, o.loop.TokenOverBudgets(level))
	}
	fmt.Fprint(w, "# HELP fanin_state_budget_exceeded_total Tasks past a budgets.state limit without progress, per phase.\n"+
		"# TYPE fanin_state_budget_exceeded_total counter\n")
	for _, phase := range model.AllBudgetPhases {
		fmt.Fprintf(w, "fanin_state_budget_exceeded_total{phase=%q} %d\n", phase, o.loop.StateBudgetExceeded(phase))
	}
	fmt.Fprint(w, "# HELP fanin_state_budget_held_total Budget checks that did not count a budget, per cause.\n"+
		"# TYPE fanin_state_budget_held_total counter\n")
	for _, why := range model.AllBudgetHolds {
		fmt.Fprintf(w, "fanin_state_budget_held_total{cause=%q} %d\n", why, o.loop.StateBudgetHeld(why))
	}
	fmt.Fprintf(w, "# HELP fanin_stall_alarms_total Stalled project loops raised to the owner.\n"+
		"# TYPE fanin_stall_alarms_total counter\nfanin_stall_alarms_total %d\n", o.loop.StallAlarms())
	fmt.Fprintf(w, "# HELP fanin_phase_violations_total Task phase changes outside the transition table.\n"+
		"# TYPE fanin_phase_violations_total counter\nfanin_phase_violations_total %d\n", o.loop.PhaseViolations())
	fmt.Fprint(w, "# HELP fanin_reconcile_loops_total Reconcile repairs that kept failing and went to the owner, per reason.\n"+
		"# TYPE fanin_reconcile_loops_total counter\n")
	for _, reason := range ReconcileReasons {
		fmt.Fprintf(w, "fanin_reconcile_loops_total{reason=%q} %d\n", reason, o.loop.ReconcileLoops(reason))
	}
	fmt.Fprint(w, "# HELP fanin_merge_retries_total Merge steps started again after an expired lease or a store error, per reason.\n"+
		"# TYPE fanin_merge_retries_total counter\n")
	for _, reason := range model.AllMergeRetryReasons {
		fmt.Fprintf(w, "fanin_merge_retries_total{reason=%q} %d\n", reason, o.loop.MergeRetries(string(reason)))
	}
	fmt.Fprintf(w, "# HELP fanin_nudges_avoided_total Nudges withheld because a budget (fix rounds, tokens, context, review or conflict nudges) was spent.\n"+
		"# TYPE fanin_nudges_avoided_total counter\nfanin_nudges_avoided_total %d\n", o.loop.NudgesAvoided())
	fmt.Fprintf(w, "# HELP fanin_reconcile_deferrals_total Reconciliation passes that waited for unread store events.\n"+
		"# TYPE fanin_reconcile_deferrals_total counter\nfanin_reconcile_deferrals_total %d\n", o.loop.ReconcileDeferrals())
	loopGauge(w, "fanin_api_streams_open", "SSE streams and waits of the API holding a slot.", o.streams.Open())
	fmt.Fprintf(w, "# HELP fanin_api_streams_refused_total SSE streams and waits refused over api.max_streams.\n"+
		"# TYPE fanin_api_streams_refused_total counter\nfanin_api_streams_refused_total %d\n", o.streams.RefusedTotal())
	if o.hosts != nil {
		writeHosts(w, o.hosts())
	}
	writeTimings(w, o.timings)
	if o.suppressed != nil {
		writeSuppressed(w, o.suppressed())
	}
	if o.dbSize != nil {
		if size, ok := o.dbSize(); ok {
			writeDBSize(w, size)
		}
	}
	if o.facts != nil {
		return writeFacts(ctx, w, o.facts, o)
	}
	return nil
}

// writeDBSize renders the database file, WAL and free bytes and the rows of each big table.
func writeDBSize(w *bytes.Buffer, size store.Size) {
	loopGauge(w, "fanin_db_bytes", "Size of the database file.", size.FileBytes())
	loopGauge(w, "fanin_db_wal_bytes", "Size of the database write-ahead log.", size.WALBytes)
	loopGauge(w, "fanin_db_free_bytes", "Bytes of the database file the free list holds.", size.FreeBytes())
	fmt.Fprint(w, "# HELP fanin_db_rows Rows of a big table, read as its highest rowid.\n# TYPE fanin_db_rows gauge\n")
	for _, table := range slices.Sorted(maps.Keys(size.Rows)) {
		fmt.Fprintf(w, "fanin_db_rows{table=%q} %d\n", table, size.Rows[table])
	}
}

// writeSuppressed renders the events the store's write budget dropped, one series per observation type.
func writeSuppressed(w *bytes.Buffer, counts map[model.EventType]int64) {
	set := map[model.EventType]bool{}
	for typ, class := range model.EventClasses {
		if class == model.EventClassObservation {
			set[typ] = true
		}
	}
	for typ := range counts {
		set[typ] = true
	}
	types := slices.Sorted(maps.Keys(set))
	fmt.Fprint(w, "# HELP fanin_events_suppressed_total Events the store's write budget dropped, per event type.\n"+
		"# TYPE fanin_events_suppressed_total counter\n")
	for _, typ := range types {
		fmt.Fprintf(w, "fanin_events_suppressed_total{type=%q} %d\n", typ, counts[typ])
	}
}

func loopGauge(w *bytes.Buffer, name, help string, n int64) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", name, help, name, name, n)
}

func gauge(w *bytes.Buffer, name, help string, projects, states []string, counts []store.Count) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	for _, p := range projects {
		for _, s := range states {
			fmt.Fprintf(w, "%s{project=%q,state=%q} %d\n", name, p, s, lookup(counts, p, s))
		}
	}
}

func lookup(counts []store.Count, project, key string) int {
	for _, c := range counts {
		if c.Project == project && c.Key == key {
			return c.N
		}
	}
	return 0
}

// projectsOf lists every project any count names, sorted; with none it lists the empty project so the series exist.
func projectsOf(groups ...[]store.Count) []string {
	set := map[string]bool{}
	for _, g := range groups {
		for _, c := range g {
			set[c.Project] = true
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}
