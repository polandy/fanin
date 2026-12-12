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
}

// statsQuery is a parsed stats request: the range, its window ending now and the project filter.
type statsQuery struct {
	rng     model.Range
	window  model.Window
	project string
	reader  StatsReader
	params  url.Values
	targets model.Targets
	markers StatsMarkers
	now     time.Time
}

// load reads the data of (from, to], narrowed to the project when one was asked for.
func (q statsQuery) load(ctx context.Context, from, to time.Time) (model.Data, error) {
	d, err := q.reader.StatsData(ctx, from, to)
	if err != nil || q.project == "" {
		return d, err
	}
	return d.ForProject(q.project), nil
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
			rng, err := model.ParseRange(r.URL.Query().Get("range"))
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "range: "+err.Error())
				return
			}
			q := statsQuery{rng: rng, window: rng.Window(s.Clock().Now()), project: r.URL.Query().Get("project"),
				reader: s.cfg.StatsRead, params: r.URL.Query(), targets: model.DefaultTargets(),
				markers: s.cfg.StatsMarkers, now: s.Clock().Now()}
			if s.cfg.StatsTargets != nil {
				q.targets = s.cfg.StatsTargets()
			}
			body, err := serve(r.Context(), q)
			var bad *badParam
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
	prev := q.window.Previous()
	d, err := q.load(ctx, prev.From, q.window.To)
	if err != nil {
		return nil, err
	}
	out := wire.StatsSummary{Range: string(q.rng), From: q.window.From, To: q.window.To, Project: q.project,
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
	return out, nil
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
		Bucket: q.rng.BucketName(), From: q.window.From, To: q.window.To, Points: []wire.StatsPoint{}}
	for _, p := range model.Series(m, d, q.window, q.rng.Unit()) {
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
	out := wire.StatsBreakdown{Metric: string(m), Unit: string(m.Unit()), By: string(by), Range: string(q.rng),
		Project: q.project, From: q.window.From, To: q.window.To, Groups: []wire.StatsGroup{}}
	for _, g := range model.Breakdown(m, by, d, q.window.Whole()) {
		out.Groups = append(out.Groups, wire.StatsGroup{Key: g.Key, Value: g.Value.Value, Samples: g.Samples,
			Coverage: g.Coverage, USDEq: g.USD})
	}
	return out, nil
}

func statsTasks(ctx context.Context, q statsQuery) (any, error) {
	m, err := q.metric()
	if err != nil {
		return nil, err
	}
	sc, err := q.window.ParseBucket(q.params.Get("bucket"), q.rng.Unit())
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
		From: from, To: to, Tasks: []wire.StatsTask{}}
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
	win := model.HealthRange.Window(q.window.To)
	d, err := q.load(ctx, win.From, win.To)
	if err != nil {
		return nil, err
	}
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
	return out, nil
}
