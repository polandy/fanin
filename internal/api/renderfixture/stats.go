package renderfixture

import (
	"context"
	"errors"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// statsReader answers the stats routes from the fixture's stats rows (SCENARIOS UI-R20).
type statsReader struct{ f *Fixture }

// within is the store's window rule: after from, up to and including to.
func within(at, from, to time.Time) bool { return at.After(from) && !at.After(to) }

// StatsData keeps the rows of (from, to]: tasks by finish, tokens by booking, CI runs by finish and the slot hours
// that start in the window.
func (r statsReader) StatsData(_ context.Context, from, to time.Time) (model.Data, error) {
	var out model.Data
	for _, t := range r.f.Stats.Tasks {
		if within(t.FinishedAt, from, to) {
			out.Tasks = append(out.Tasks, t)
		}
	}
	for _, t := range r.f.Stats.Tokens {
		if within(t.At, from, to) {
			out.Tokens = append(out.Tokens, t)
		}
	}
	for _, c := range r.f.Stats.CI {
		if within(c.At, from, to) {
			out.CI = append(out.CI, c)
		}
	}
	for _, s := range r.f.Stats.Slots {
		if !s.Hour.Before(from.Truncate(time.Hour)) && s.Hour.Before(to) {
			out.Slots = append(out.Slots, s)
		}
	}
	return out, nil
}

// StatsWatermark reports the fixture's facts as current and its slot hours as reaching the fixture's now.
func (r statsReader) StatsWatermark(context.Context) (model.Watermark, error) {
	return model.Watermark{FactsVersion: model.FactsVersion, SlotHorizon: r.f.Now}, nil
}

// errMarkerReadOnly is what the fixture answers to a marker command: the owner commands change nothing here.
var errMarkerReadOnly = errors.New("renderfixture: the marker store is read-only; the fixture changes nothing")

// markerReader lists the fixture's markers (SCENARIOS UI-R20); the commands are not wired.
type markerReader struct{ f *Fixture }

// StatsMarkers keeps the markers of (from, to].
func (r markerReader) StatsMarkers(_ context.Context, from, to time.Time) ([]model.Marker, error) {
	var out []model.Marker
	for _, m := range r.f.Markers {
		if within(m.At, from, to) {
			out = append(out, m)
		}
	}
	return out, nil
}

// AddStatsMarker refuses: the fixture is read-only.
func (markerReader) AddStatsMarker(context.Context, model.Marker) (model.Marker, error) {
	return model.Marker{}, errMarkerReadOnly
}

// StatsMarker refuses: the fixture is read-only.
func (markerReader) StatsMarker(context.Context, int64) (model.Marker, error) {
	return model.Marker{}, errMarkerReadOnly
}

// learnReader lists the fixture's learn tasks (SCENARIOS LR-9).
type learnReader struct{ f *Fixture }

// LearnRows keeps the learn tasks of project, every one for "".
func (r learnReader) LearnRows(_ context.Context, project string, _ time.Time) ([]model.LearnRow, error) {
	var out []model.LearnRow
	for _, l := range r.f.Learn {
		if project == "" || l.Project == project {
			out = append(out, l)
		}
	}
	return out, nil
}
