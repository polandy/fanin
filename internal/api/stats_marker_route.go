package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// StatsMarkers keeps the change markers the stats compare is made around (SCENARIOS SF-38).
type StatsMarkers interface {
	AddStatsMarker(ctx context.Context, m model.Marker) (model.Marker, error)
	StatsMarkers(ctx context.Context, from, to time.Time) ([]model.Marker, error)
	StatsMarker(ctx context.Context, id int64) (model.Marker, error)
}

// errNoMarkerStore is the 500 of a fanind built without the marker store.
var errNoMarkerStore = errors.New("fanind runs without the stats marker store; build api.Config with StatsMarkers")

func markerDTO(m model.Marker) wire.StatsMarker {
	return wire.StatsMarker{ID: m.ID, At: m.At, Kind: string(m.Kind), Label: m.Label}
}

// markersIn lists the markers in (from, to] as wire values, never nil.
func (q statsQuery) markersIn(ctx context.Context, from, to time.Time) ([]wire.StatsMarker, error) {
	if q.markers == nil {
		return nil, errNoMarkerStore
	}
	ms, err := q.markers.StatsMarkers(ctx, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]wire.StatsMarker, 0, len(ms))
	for _, m := range ms {
		out = append(out, markerDTO(m))
	}
	return out, nil
}

// statsMarkerList lists the markers of the range, or all up to now without a range parameter.
func statsMarkerList(ctx context.Context, q statsQuery) (any, error) {
	from := time.Time{}
	if q.params.Get("range") != "" {
		from = q.window.From
	}
	ms, err := q.markersIn(ctx, from, q.now)
	if err != nil {
		return nil, err
	}
	return wire.StatsMarkers{Markers: ms}, nil
}

// statsMarkerCreate sets a marker; the route is a command, so it needs the owner.
func statsMarkerCreate(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.StatsMarkers == nil {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, errNoMarkerStore.Error())
			return
		}
		var req wire.StatsMarkerRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
				`body: send {"label": "<text>", "kind": "release|config|manual", "at": "<RFC 3339>"}: `+err.Error())
			return
		}
		kind, err := model.ParseMarkerKind(req.Kind)
		if err != nil {
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "kind: "+err.Error())
			return
		}
		m := model.Marker{Kind: kind, Label: req.Label}
		if req.At != "" {
			if m.At, err = time.Parse(time.RFC3339, req.At); err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "at: "+err.Error()+"; use an RFC 3339 time")
				return
			}
		}
		made, err := s.cfg.StatsMarkers.AddStatsMarker(r.Context(), m)
		switch {
		case errors.Is(err, store.ErrInvalid):
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		case err != nil:
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "set the marker: "+err.Error())
		default:
			WriteJSON(w, http.StatusCreated, markerDTO(made))
		}
	})
}

// statsCompare answers every measure before and after a marker over windows of equal length.
func statsCompare(ctx context.Context, q statsQuery) (any, error) {
	raw := q.params.Get("marker")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, &badParam{name: "marker", err: errors.New("send the numeric ID of a marker from GET /api/v1/stats/markers")}
	}
	span, err := model.ParseCompareSpan(q.params.Get("window"))
	if err != nil {
		return nil, &badParam{name: "window", err: err}
	}
	if q.markers == nil {
		return nil, errNoMarkerStore
	}
	m, err := q.markers.StatsMarker(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &notFound{err: err}
	}
	if err != nil {
		return nil, err
	}
	before, after, err := model.CompareWindows(m.At, q.now, span)
	if err != nil {
		return nil, &badParam{name: "marker", err: err}
	}
	d, err := q.load(ctx, before.From, after.To)
	if err != nil {
		return nil, err
	}
	window := q.params.Get("window")
	if window == "" {
		window = string(model.DefaultRange)
	}
	out := wire.StatsCompare{Marker: markerDTO(m), Window: window, SpanSeconds: int64(before.To.Sub(before.From).Seconds()),
		Project: q.project, MinSample: q.targets.Regression.MinSample,
		Before:  wire.StatsCompareWindow{From: before.From, To: before.To},
		After:   wire.StatsCompareWindow{From: after.From, To: after.To},
		Metrics: []wire.StatsCompareMetric{}, Projects: []wire.StatsCompareProject{}}
	for _, meas := range model.Measures {
		c := model.CompareMeasure(meas, d, before, after, q.targets.Regression.MinSample)
		out.Metrics = append(out.Metrics, wire.StatsCompareMetric{Metric: string(meas), Unit: string(meas.Unit()),
			LowerIsBetter: meas.LowerIsBetter(), Change: c.Change, TooLittleData: c.TooLittleData,
			Before: wire.StatsCompareSide{Value: c.Before.Value, Samples: c.Before.Samples, USDEq: c.Before.USD},
			After:  wire.StatsCompareSide{Value: c.After.Value, Samples: c.After.Samples, USDEq: c.After.USD}})
	}
	for _, e := range model.ProjectMix(d, before, after) {
		out.Projects = append(out.Projects, wire.StatsCompareProject{Project: e.Project, Before: e.Before, After: e.After})
	}
	return out, nil
}

// notFound is a marker the caller named that does not exist; it answers 404.
type notFound struct{ err error }

func (e *notFound) Error() string { return e.err.Error() }

func (e *notFound) Unwrap() error { return e.err }
