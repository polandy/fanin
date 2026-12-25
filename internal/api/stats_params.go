package api

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// dataFrom is the first ledger day when the window starts before it, else nil (SCENARIOS SF-55).
func (q statsQuery) dataFrom(d model.Data) *time.Time {
	if d.DataFrom.IsZero() || !q.window.From.Before(d.DataFrom) {
		return nil
	}
	t := d.DataFrom
	return &t
}

// coveredFrom is when tasks started to carry found_by when the window starts before it, else nil (SCENARIOS SF-104).
func (q statsQuery) coveredFrom(d model.Data) *time.Time {
	if d.EscapesFrom.IsZero() || !q.window.From.Before(d.EscapesFrom) {
		return nil
	}
	t := d.EscapesFrom
	return &t
}

// projectList is the project set as the answers carry it: never nil.
func (q statsQuery) projectList() []string {
	if q.projects == nil {
		return []string{}
	}
	return q.projects
}

// parseStatsQuery reads range or from/to, tz and the repeatable project parameter; a bad one is a badParam.
func parseStatsQuery(s *Server, v url.Values) (statsQuery, error) {
	now := s.Clock().Now()
	span, err := model.ParseSpan(model.SpanParams{Range: v.Get("range"), From: v.Get("from"), To: v.Get("to"),
		TZ: v.Get("tz")}, now)
	if err != nil {
		name := "range"
		if errors.Is(err, model.ErrWindow) {
			name = "window"
		}
		return statsQuery{}, &badParam{name: name, err: err}
	}
	var set []string
	for _, p := range v["project"] {
		if p != "" && !slices.Contains(set, p) {
			set = append(set, p)
		}
	}
	if s.cfg.Projects != nil {
		known := s.cfg.Projects()
		for _, p := range set {
			if !slices.Contains(known, p) {
				return statsQuery{}, &badParam{name: "project", err: fmt.Errorf("%w %q; use one of %s or leave project "+
					"out for all", errUnknownProject, p, strings.Join(known, ", "))}
			}
		}
	}
	q := statsQuery{span: span, rng: span.Range, window: span.Window, projects: set, params: v,
		targets: model.DefaultTargets(), markers: s.cfg.StatsMarkers, now: now, loss: s.cfg.CacheLoss,
		reader: s.cfg.StatsRead, cost: s.cfg.StatsCost, usage: s.cfg.UsageReadings}
	if len(set) == 1 {
		q.project = set[0]
	}
	if s.cfg.StatsTargets != nil {
		q.targets = s.cfg.StatsTargets()
	}
	return q, nil
}

// tz is the IANA name of the span's time zone.
func (q statsQuery) tz() string {
	if q.span.Loc == nil {
		return time.UTC.String()
	}
	return q.span.Loc.String()
}
