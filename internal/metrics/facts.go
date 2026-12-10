package metrics

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/stats"
	"github.com/polandy/fanin/internal/store"
)

// UnknownModel labels the tokens of a run whose model name the ledger does not know.
const UnknownModel = "unknown"

// Stage labels fanin_task_stage_duration_seconds.
const (
	StageQueue          = "queue"
	StageImplementation = "implementation"
	StageGate           = "gate"
)

// Bucket upper bounds in seconds, from the metrics concept.
var (
	// CycleBuckets are the buckets of the cycle and stage durations.
	CycleBuckets = []float64{300, 900, 1800, 3600, 7200, 14400, 28800, 86400}
	// QuestionWaitBuckets are the buckets of the owner question wait.
	QuestionWaitBuckets = []float64{60, 300, 900, 3600, 14400, 43200}
)

// Kinds of the owner question counter.
var questionKinds = []model.QuestionClass{model.QuestionReal, model.QuestionArtefact}

// outcomes are the finished outcomes fanin_tasks_finished_total lists per project.
var outcomes = []stats.Outcome{stats.OutcomeMerged, stats.OutcomeDone, stats.OutcomeFailed, stats.OutcomeCanceled}

// runPhases are the phases a run's tokens are booked in.
var runPhases = []model.Phase{model.PhaseImplementation, model.PhaseFix, model.PhaseNudge}

// verdicts are the review verdicts fanin_reviews_total lists per project.
var verdicts = []model.ReviewVerdict{model.ReviewReady, model.ReviewNotReady, model.ReviewFailed}

// ciConclusions are the CI conclusions fanin_ci_runs_total lists per project.
var ciConclusions = []model.CIConclusion{model.CIConclusionSuccess, model.CIConclusionFailure, model.CIConclusionCancelled}

// FactsSource is what the derived metrics read: the store, or a fake in tests.
type FactsSource interface {
	MetricsData(ctx context.Context) (store.MetricsData, error)
}

// WithFacts adds the metrics derived from the stats facts, the CI runs and the slot hours.
func WithFacts(src FactsSource) Option {
	return func(o *options) { o.facts = src }
}

// writeFacts renders the derived metrics; every counter is a sum over stored rows, so a restart changes none.
func writeFacts(ctx context.Context, w *bytes.Buffer, src FactsSource, o options) error {
	d, err := src.MetricsData(ctx)
	if err != nil {
		return fmt.Errorf("metrics: derived facts: %w", err)
	}
	projects := factProjects(d)
	var cycle, queue, impl, gate []sample
	merged := map[string]int64{}
	finished, firstReviews := map[string]map[string]int{}, map[string]int{}
	nudges, questions := map[string]int{}, map[string]int{}
	for _, t := range d.Tasks {
		if t.Outcome != stats.OutcomeOpen {
			bump(finished, t.Project, string(t.Outcome))
		}
		if t.FirstReview != "" {
			firstReviews[string(t.FirstReview)]++
		}
		for k, n := range t.Nudges {
			nudges[k] += n
		}
		questions[string(model.QuestionReal)] += t.RealQuestions
		questions[string(model.QuestionArtefact)] += t.ArtefactQuestions
		if t.Outcome != stats.OutcomeMerged {
			continue
		}
		merged[t.Project] = max(merged[t.Project], t.FinishedAt.Unix())
		if s, ok := span(t.FirstStartedAt, t.FinishedAt); ok {
			cycle = append(cycle, sample{t.Project, s})
		}
		if s, ok := span(t.CreatedAt, t.FirstStartedAt); ok {
			queue = append(queue, sample{"", s})
		}
		if s, ok := span(t.FirstStartedAt, t.FirstGatingAt); ok {
			impl = append(impl, sample{"", s})
		}
		if s, ok := span(t.FirstGatingAt, t.FinishedAt); ok {
			gate = append(gate, sample{"", s})
		}
	}
	histogram(w, "fanin_task_cycle_duration_seconds", "Seconds from the first run start to the merge of a merged task.",
		"project", projects, CycleBuckets, cycle)
	fmt.Fprint(w, "# HELP fanin_task_stage_duration_seconds Seconds a merged task spent per stage.\n"+
		"# TYPE fanin_task_stage_duration_seconds histogram\n")
	for _, st := range []struct {
		stage   string
		samples []sample
	}{{StageQueue, queue}, {StageImplementation, impl}, {StageGate, gate}} {
		histogramSeries(w, "fanin_task_stage_duration_seconds", "stage", st.stage, CycleBuckets, st.samples)
	}
	counterRows(w, "fanin_tasks_finished_total", "Tasks that reached an outcome.", func(emit emitFn) {
		for _, p := range projects {
			for _, o := range outcomes {
				emit(fmt.Sprintf("project=%q,outcome=%q", p, o), int64(finished[p][string(o)]))
			}
		}
	})
	counterRows(w, "fanin_reviews_total", "Review results per verdict.", func(emit emitFn) {
		for _, p := range projects {
			for _, v := range verdicts {
				emit(fmt.Sprintf("project=%q,verdict=%q", p, v), int64(lookup(d.Reviews, p, string(v))))
			}
		}
	})
	counterRows(w, "fanin_first_reviews_total", "First review verdicts of tasks.", func(emit emitFn) {
		for _, v := range []model.ReviewVerdict{model.ReviewReady, model.ReviewNotReady} {
			emit(fmt.Sprintf("verdict=%q", v), int64(firstReviews[string(v)]))
		}
	})
	counterRows(w, "fanin_ci_runs_total", "CI runs the gate read, per conclusion.", func(emit emitFn) {
		for _, p := range projects {
			for _, c := range ciConclusions {
				emit(fmt.Sprintf("project=%q,conclusion=%q", p, c), int64(lookup(d.CIRuns, p, string(c))))
			}
		}
	})
	perProject := func(name, help string, counts []store.Count) {
		counterRows(w, name, help, func(emit emitFn) {
			for _, p := range projects {
				emit(fmt.Sprintf("project=%q", p), int64(lookup(counts, p, "")))
			}
		})
	}
	perProject("fanin_ci_flakes_total", "Green CI runs on a head where the same check ran red before.", d.CIFlakes)
	perProject("fanin_reverts_total", "Revert PRs seen for a merged task.", d.CIReverts)
	counterRows(w, "fanin_nudges_by_kind_total", "Nudges sent to workers, per kind.", func(emit emitFn) {
		for _, k := range sortedKeys(nudges) {
			emit(fmt.Sprintf("kind=%q", k), int64(nudges[k]))
		}
	})
	counterRows(w, "fanin_owner_questions_total", "Questions asked, per class.", func(emit emitFn) {
		for _, k := range questionKinds {
			emit(fmt.Sprintf("kind=%q", k), int64(questions[string(k)]))
		}
	})
	waits := make([]sample, len(d.QuestionWaits))
	for i, s := range d.QuestionWaits {
		waits[i] = sample{"", s}
	}
	histogram(w, "fanin_owner_question_wait_seconds", "Seconds an answered real question waited for the owner.",
		"", nil, QuestionWaitBuckets, waits)
	writeTokens(w, d, projects)
	slots(w, d)
	gaugeRows(w, "fanin_last_merge_timestamp_seconds", "Unix time of the newest merge per project, 0 without one.",
		func(emit emitFn) {
			for _, p := range projects {
				emit(fmt.Sprintf("project=%q", p), merged[p])
			}
		})
	gaugeRows(w, "fanin_oldest_queued_task_timestamp_seconds", "Unix time the oldest queued task was created, 0 without one.",
		func(emit emitFn) { emit("", unix(d.OldestQueued)) })
	since, _ := o.loop.OldestGate()
	gaugeRows(w, "fanin_oldest_gate_episode_timestamp_seconds", "Unix time the oldest open gate episode began, 0 without one.",
		func(emit emitFn) { emit("", unix(since)) })
	writeStateAge(w, d, projects, o)
	gaugeRows(w, "fanin_stats_rollup_last_success_timestamp_seconds",
		"Unix time of the last event the stats rollup reached, 0 before its first update.",
		func(emit emitFn) { emit("", unix(d.RollupAt)) })
	return nil
}

func writeTokens(w *bytes.Buffer, d store.MetricsData, projects []string) {
	byPhase := map[string]map[string]int64{}
	byModel := map[string]int64{}
	usd := map[string]float64{}
	for _, r := range d.Runs {
		for ph, n := range map[model.Phase]int64{model.PhaseImplementation: r.Implementation, model.PhaseFix: r.Fix,
			model.PhaseNudge: r.Nudge} {
			if byPhase[r.Project] == nil {
				byPhase[r.Project] = map[string]int64{}
			}
			byPhase[r.Project][string(ph)] += n
		}
		m := r.Model
		if m == "" {
			m = UnknownModel
		}
		byModel[m] += r.BillableTokens
		if r.USDEq != nil {
			usd[r.Project] += *r.USDEq
		}
	}
	counterRows(w, "fanin_billable_tokens_total", "Billable tokens of runs, per phase.", func(emit emitFn) {
		for _, p := range projects {
			for _, ph := range runPhases {
				emit(fmt.Sprintf("project=%q,phase=%q", p, ph), byPhase[p][string(ph)])
			}
		}
	})
	counterRows(w, "fanin_model_billable_tokens_total", "Billable tokens of runs, per model.", func(emit emitFn) {
		for _, m := range sortedKeys(byModel) {
			emit(fmt.Sprintf("model=%q", m), byModel[m])
		}
	})
	fmt.Fprint(w, "# HELP fanin_cost_usd_total List-price USD equivalent of the priced runs.\n# TYPE fanin_cost_usd_total counter\n")
	for _, p := range projects {
		fmt.Fprintf(w, "fanin_cost_usd_total{project=%q} %s\n", p, strconv.FormatFloat(usd[p], 'g', -1, 64))
	}
}

func slots(w *bytes.Buffer, d store.MetricsData) {
	hosts := map[string]bool{}
	for _, m := range []map[string]int{d.Capacity, d.SlotsBusy} {
		for h := range m {
			hosts[h] = true
		}
	}
	for h := range d.SlotBusySeconds {
		hosts[h] = true
	}
	names := sortedKeys(hosts)
	gaugeRows(w, "fanin_slots_busy", "Runs holding a slot, per host.", func(emit emitFn) {
		for _, h := range names {
			emit(fmt.Sprintf("host=%q", h), int64(d.SlotsBusy[h]))
		}
	})
	gaugeRows(w, "fanin_slots_capacity", "Slots a host offers; 0 while it is unreachable.", func(emit emitFn) {
		for _, h := range names {
			emit(fmt.Sprintf("host=%q", h), int64(d.Capacity[h]))
		}
	})
	counterRows(w, "fanin_slot_busy_seconds_total", "Slot-seconds spent running, per host.", func(emit emitFn) {
		for _, h := range names {
			emit(fmt.Sprintf("host=%q", h), d.SlotBusySeconds[h])
		}
	})
}

// sample is one observed duration of a histogram, with the project it belongs to when the metric has one.
type sample struct {
	project string
	seconds float64
}

type emitFn func(labels string, v int64)

func counterRows(w *bytes.Buffer, name, help string, rows func(emit emitFn)) {
	typedRows(w, name, help, "counter", rows)
}

func gaugeRows(w *bytes.Buffer, name, help string, rows func(emit emitFn)) {
	typedRows(w, name, help, "gauge", rows)
}

func typedRows(w *bytes.Buffer, name, help, typ string, rows func(emit emitFn)) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	rows(func(labels string, v int64) {
		if labels == "" {
			fmt.Fprintf(w, "%s %d\n", name, v)
			return
		}
		fmt.Fprintf(w, "%s{%s} %d\n", name, labels, v)
	})
}

// histogram writes one histogram metric; with label set it writes one series per value, else one series.
func histogram(w *bytes.Buffer, name, help, label string, values []string, buckets []float64, samples []sample) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", name, help, name)
	if label == "" {
		histogramSeries(w, name, "", "", buckets, samples)
		return
	}
	for _, v := range values {
		var mine []sample
		for _, s := range samples {
			if s.project == v {
				mine = append(mine, s)
			}
		}
		histogramSeries(w, name, label, v, buckets, mine)
	}
}

func histogramSeries(w *bytes.Buffer, name, label, value string, buckets []float64, samples []sample) {
	prefix, suffix := "", ""
	if label != "" {
		prefix, suffix = fmt.Sprintf("%s=%q,", label, value), fmt.Sprintf("{%s=%q}", label, value)
	}
	var sum float64
	counts := make([]int, len(buckets))
	for _, s := range samples {
		sum += s.seconds
		for i, le := range buckets {
			if s.seconds <= le {
				counts[i]++
			}
		}
	}
	for i, le := range buckets {
		fmt.Fprintf(w, "%s_bucket{%sle=%q} %d\n", name, prefix, strconv.FormatFloat(le, 'g', -1, 64), counts[i])
	}
	fmt.Fprintf(w, "%s_bucket{%sle=\"+Inf\"} %d\n%s_sum%s %s\n%s_count%s %d\n", name, prefix, len(samples),
		name, suffix, strconv.FormatFloat(sum, 'g', -1, 64), name, suffix, len(samples))
}

// span is the seconds from a to b; ok is false when either is unset or b is before a.
func span(a, b time.Time) (float64, bool) {
	if a.IsZero() || b.IsZero() || b.Before(a) {
		return 0, false
	}
	return b.Sub(a).Seconds(), true
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func bump(m map[string]map[string]int, a, b string) {
	if m[a] == nil {
		m[a] = map[string]int{}
	}
	m[a][b]++
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// factProjects lists every project any derived row names, sorted; with none it lists the empty project.
func factProjects(d store.MetricsData) []string {
	set := map[string]bool{}
	for _, t := range d.Tasks {
		set[t.Project] = true
	}
	for _, r := range d.Runs {
		set[r.Project] = true
	}
	for _, r := range d.StateSince {
		set[r.Project] = true
	}
	for _, g := range [][]store.Count{d.Reviews, d.CIRuns, d.CIFlakes, d.CIReverts} {
		for _, c := range g {
			set[c.Project] = true
		}
	}
	out := sortedKeys(set)
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

// writeStateAge renders the longest time a task of each project has been in each open state, at scrape time.
func writeStateAge(w *bytes.Buffer, d store.MetricsData, projects []string, o options) {
	age := map[string]int64{}
	for _, r := range d.StateSince {
		if o.clk != nil {
			age[r.Project+"\x00"+r.State] = max(0, int64(o.clk.Now().Sub(r.Since)/time.Second))
		}
	}
	gaugeRows(w, "fanin_task_state_age_seconds", "Seconds the longest-waiting task of a project has been in its state.",
		func(emit emitFn) {
			for _, p := range projects {
				for _, s := range model.AllTaskStates {
					if s == model.TaskDone || s == model.TaskCanceled {
						continue
					}
					emit(fmt.Sprintf("project=%q,state=%q", p, s), age[p+"\x00"+string(s)])
				}
			}
		})
}
