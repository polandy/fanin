package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// StatsReader reads what the stats queries compute over a window and how far the derived tables reach.
type StatsReader interface {
	StatsData(ctx context.Context, from, to time.Time) (model.Data, error)
	StatsWatermark(ctx context.Context) (model.Watermark, error)
}

func init() { RegisterBuiltin(registerStatsQueries) }

// registerStatsQueries serves the read-only stats routes (SCENARIOS SF-18 to SF-23).
func registerStatsQueries(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/stats/summary", Handler: statsHandler(statsSummary)})
	r.Add(Route{Pattern: "GET /api/v1/stats/series", Handler: statsHandler(statsSeries)})
	r.Add(Route{Pattern: "GET /api/v1/stats/breakdown", Handler: statsHandler(statsBreakdown)})
	r.Add(Route{Pattern: "GET /api/v1/stats/tasks", Handler: statsHandler(statsTasks)})
	r.Add(Route{Pattern: "GET /api/v1/stats/markers", Handler: statsHandler(statsMarkerList)})
	r.Add(Route{Pattern: "GET /api/v1/stats/compare", Handler: statsHandler(statsCompare)})
	r.Add(Route{Pattern: "POST /api/v1/stats/markers", Handler: statsMarkerCreate})
	r.Add(Route{Pattern: "GET /api/v1/stats/health", Handler: statsHandler(statsHealth)})
	r.Add(Route{Pattern: "GET /api/v1/stats/cache-loss", Handler: statsHandler(statsCacheLoss)})
	r.Add(Route{Pattern: "GET /api/v1/stats/token-cost", Handler: statsHandler(statsTokenCost)})
	r.Add(Route{Pattern: "GET /api/v1/stats/cost", Handler: statsHandler(statsCost)})
	r.Add(Route{Pattern: "GET /api/v1/stats/view", Handler: statsHandler(statsView)})
}

// statsQuery is a parsed stats request: the span (range or from/to, time zone, bucket) and the project set.
type statsQuery struct {
	span   model.Span
	rng    model.Range
	window model.Window
	// projects is the project set, empty for all; project is its one member, else empty.
	projects []string
	project  string
	reader   StatsReader
	params   url.Values
	targets  model.Targets
	markers  StatsMarkers
	now      time.Time
	loss     CacheLossReader
	cost     func() model.CostConfig
	usage    func() []model.UsageReading
}

// load reads the data of (from, to], narrowed to the project set when one was asked for.
func (q statsQuery) load(ctx context.Context, from, to time.Time) (model.Data, error) {
	d, err := q.reader.StatsData(ctx, from, to)
	if err != nil {
		return d, err
	}
	return d.ForProjects(q.projects), nil
}

// statsHandler parses range and project, answers 400 on a bad parameter and 500 on an unreadable store.
func statsHandler(serve func(ctx context.Context, q statsQuery) (any, error)) func(*Server) http.Handler {
	return func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.StatsRead == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the stats reader; build api.Config with StatsRead")
				return
			}
			var bad *badParam
			q, err := parseStatsQuery(s, r.URL.Query())
			if errors.As(err, &bad) {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, bad.Error())
				return
			}
			body, err := serve(r.Context(), q)
			var missing *notFound
			switch {
			case errors.As(err, &missing):
				WriteError(w, http.StatusNotFound, wire.CodeNotFound, missing.Error())
			case errors.As(err, &bad):
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, bad.Error())
			case err != nil:
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "read the stats: "+err.Error())
			default:
				WriteJSON(w, http.StatusOK, body)
			}
		})
	}
}

// badParam is a query parameter the caller can fix; it answers 400.
type badParam struct {
	name string
	err  error
}

func (e *badParam) Error() string { return e.name + ": " + e.err.Error() }

func (e *badParam) Unwrap() error { return e.err }

// metric parses the required metric parameter.
func (q statsQuery) metric() (model.Measure, error) {
	m, err := model.ParseMeasure(q.params.Get("metric"))
	if err != nil {
		return "", &badParam{name: "metric", err: err}
	}
	return m, nil
}

func statsSummary(ctx context.Context, q statsQuery) (any, error) {
	d, err := q.load(ctx, q.window.Previous().From, q.window.To)
	if err != nil {
		return nil, err
	}
	return q.summaryOf(d), nil
}

// summaryOf answers every measure over the window and the span before it from d.
func (q statsQuery) summaryOf(d model.Data) wire.StatsSummary {
	prev := q.window.Previous()
	out := wire.StatsSummary{Range: string(q.rng), From: q.window.From, To: q.window.To, Project: q.project,
		Projects: q.projectList(), TZ: q.tz(), DataFrom: q.dataFrom(d), CoveredFrom: q.coveredFrom(d),
		Metrics: []wire.StatsMetric{}}
	for _, m := range model.Measures {
		cur, before := model.Compute(m, d, q.window.Whole()), model.Compute(m, d, prev.Whole())
		a := q.targets.Assess(m, cur, before)
		wm := wire.StatsMetric{Metric: string(m), Unit: string(m.Unit()), Value: cur.Value,
			Previous: before.Value, Samples: cur.Samples, Coverage: cur.Coverage, USDEq: cur.USD,
			LowerIsBetter: m.LowerIsBetter(), Status: string(a.Status), Regressed: a.Regressed, Change: a.Change}
		if a.Target != nil {
			wm.TargetMin, wm.TargetMax = a.Target.Min, a.Target.Max
		}
		out.Metrics = append(out.Metrics, wm)
	}
	sle := q.targets.SLE(d, q.window.Whole())
	out.SLE = wire.StatsSLE{Percentile: sle.Percentile, TargetSeconds: sle.TargetSeconds,
		ObservedSeconds: sle.Observed, WithinTarget: sle.WithinTarget, Samples: sle.Samples, Met: sle.Met}
	return out
}

func statsSeries(ctx context.Context, q statsQuery) (any, error) {
	m, err := q.metric()
	if err != nil {
		return nil, err
	}
	d, err := q.load(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	out := wire.StatsSeries{Metric: string(m), Unit: string(m.Unit()), Range: string(q.rng), Project: q.project,
		Projects: q.projectList(), TZ: q.tz(), DataFrom: q.dataFrom(d), CoveredFrom: q.coveredFrom(d),
		Bucket: string(q.span.Bucket),
		From:   q.window.From, To: q.window.To, Points: []wire.StatsPoint{}}
	for _, p := range model.Series(m, d, q.span) {
		out.Points = append(out.Points, wire.StatsPoint{Start: p.Start, Value: p.Value.Value, Samples: p.Samples,
			USDEq: p.USD})
	}
	out.Markers = []wire.StatsMarker{}
	if q.markers != nil {
		if out.Markers, err = q.markersIn(ctx, q.window.From, q.window.To); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func statsBreakdown(ctx context.Context, q statsQuery) (any, error) {
	m, err := q.metric()
	if err != nil {
		return nil, err
	}
	by, err := model.ParseDimension(m, q.params.Get("by"))
	if err != nil {
		return nil, &badParam{name: "by", err: err}
	}
	d, err := q.load(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	return q.breakdownOf(m, by, d), nil
}

// breakdownOf splits measure m by dimension by over the window from d.
func (q statsQuery) breakdownOf(m model.Measure, by model.Dimension, d model.Data) wire.StatsBreakdown {
	out := wire.StatsBreakdown{Metric: string(m), Unit: string(m.Unit()), By: string(by), Range: string(q.rng),
		Project: q.project, Projects: q.projectList(), TZ: q.tz(), DataFrom: q.dataFrom(d),
		CoveredFrom: q.coveredFrom(d), From: q.window.From, To: q.window.To, Groups: []wire.StatsGroup{}}
	for _, g := range model.Breakdown(m, by, d, q.window.Whole()) {
		out.Groups = append(out.Groups, wire.StatsGroup{Key: g.Key, Value: g.Value.Value, Samples: g.Samples,
			Coverage: g.Coverage, USDEq: g.USD})
	}
	return out
}

func statsTasks(ctx context.Context, q statsQuery) (any, error) {
	m, err := q.metric()
	if err != nil {
		return nil, err
	}
	sc, err := q.span.ParseBucket(q.params.Get("bucket"))
	if err != nil {
		return nil, &badParam{name: "bucket", err: err}
	}
	d, err := q.load(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	rows, err := model.Drill(m, d, sc)
	if err != nil {
		return nil, &badParam{name: "metric", err: err}
	}
	from, to := sc.Span()
	out := wire.StatsTasks{Metric: string(m), Unit: string(m.Unit()), Range: string(q.rng), Project: q.project,
		Projects: q.projectList(), TZ: q.tz(), DataFrom: q.dataFrom(d), From: from, To: to, Tasks: []wire.StatsTask{}}
	for _, c := range rows {
		t := wire.StatsTask{TaskID: string(c.TaskID), Project: c.Project, Value: c.Value.Value, Samples: c.Samples,
			USDEq: c.USD}
		if c.TaskID != "" {
			t.URL = notify.TaskPath + string(c.TaskID)
		}
		out.Tasks = append(out.Tasks, t)
	}
	return out, nil
}

// statsHealth ignores range: coverage and gaps are always over model.HealthRange.
func statsHealth(ctx context.Context, q statsQuery) (any, error) {
	wm, err := q.reader.StatsWatermark(ctx)
	if err != nil {
		return nil, err
	}
	win := q.healthWindow()
	d, err := q.load(ctx, win.From, win.To)
	if err != nil {
		return nil, err
	}
	return q.healthOf(wm, d), nil
}

// healthWindow is the window health measures over, whatever the range.
func (q statsQuery) healthWindow() model.Window { return model.HealthRange.Window(q.window.To) }

// healthOf answers the watermark, coverage and gaps over the health window from d.
func (q statsQuery) healthOf(wm model.Watermark, d model.Data) wire.StatsHealth {
	win := q.healthWindow()
	out := wire.StatsHealth{LastSeq: wm.LastSeq, EventSeq: wm.EventSeq, Behind: max(wm.EventSeq-wm.LastSeq, 0),
		FactsVersion: wm.FactsVersion, WantVersion: model.FactsVersion, CompactedTo: wm.CompactedTo,
		SlotHorizon: wm.SlotHorizon, From: win.From, To: win.To, Coverage: []wire.StatsCoverage{},
		Gaps: []wire.StatsGap{}}
	for _, m := range model.Measures {
		v := model.Compute(m, d, win.Whole())
		out.Coverage = append(out.Coverage, wire.StatsCoverage{Metric: string(m), Samples: v.Samples,
			Coverage: v.Coverage})
	}
	for _, g := range model.Gaps(wm, d) {
		out.Gaps = append(out.Gaps, wire.StatsGap{Kind: string(g.Kind), Count: g.Count})
	}
	return out
}

// statsViewBreakdown is one split the full Stats view shows.
type statsViewBreakdown struct {
	metric model.Measure
	by     model.Dimension
}

// statsViewBreakdowns are the splits GET /api/v1/stats/view answers, in this order (SCENARIOS SF-44).
var statsViewBreakdowns = []statsViewBreakdown{
	{model.MeasureSlotUtilisation, model.DimHost}, {model.MeasureTokens, model.DimModel},
	{model.MeasureCIRed, model.DimProject}, {model.MeasureArbiterRulings, model.DimProject},
	{model.MeasureArbiterAnswered, model.DimProject}, {model.MeasureArbiterAgreed, model.DimProject},
	{model.MeasureArbiterAgreement, model.DimProject}, {model.MeasureMerged, model.DimProject},
	{model.MeasureFirstReview, model.DimModel}, {model.MeasureRunsPerMerge, model.DimModel},
	{model.MeasureTokensPerMerge, model.DimModel}, {model.MeasureFirstReview, model.DimSize},
	{model.MeasureRunsPerMerge, model.DimSize}, {model.MeasureTokensPerMerge, model.DimSize},
}

// statsView answers the summary, health and breakdowns of the full view from one store read over the widest window
// they need; each part is cut to its own window, so it equals its own route's answer (SCENARIOS SF-44).
func statsView(ctx context.Context, q statsQuery) (any, error) {
	wm, err := q.reader.StatsWatermark(ctx)
	if err != nil {
		return nil, err
	}
	prev, health := q.window.Previous(), q.healthWindow()
	from := prev.From
	if health.From.Before(from) {
		from = health.From
	}
	all, err := q.reader.StatsData(ctx, from, q.window.To)
	if err != nil {
		return nil, err
	}
	d := all.ForProjects(q.projects)
	out := wire.StatsView{Summary: q.summaryOf(d.Window(prev.From, q.window.To)),
		Health: q.healthOf(wm, d.Window(health.From, health.To)), Breakdowns: []wire.StatsBreakdown{}}
	cur := d.Window(q.window.From, q.window.To)
	for _, b := range statsViewBreakdowns {
		out.Breakdowns = append(out.Breakdowns, q.breakdownOf(b.metric, b.by, cur))
	}
	out.TokenCost = q.tokenCostOf(cur)
	out.Cost = q.costOf(all.Window(q.window.From, q.window.To))
	out.DataFrom = nil
	if !all.DataFrom.IsZero() {
		out.DataFrom = &all.DataFrom
	}
	return out, nil
}
