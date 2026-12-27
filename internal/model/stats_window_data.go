package model

import "time"

// Window keeps the rows of (from, to] and the slot hours from the hour of from up to to: what a store read of that
// window answers (SCENARIOS SF-43).
func (d Data) Window(from, to time.Time) Data {
	in := func(at time.Time) bool { return at.After(from) && !at.After(to) }
	hour := from.Truncate(time.Hour)
	inHour := func(h time.Time) bool { return !h.Before(hour) && h.Before(to) }
	return Data{
		Tasks:         keep(d.Tasks, func(t TaskFacts) bool { return in(t.FinishedAt) }),
		Tokens:        keep(d.Tokens, func(r TokenRow) bool { return in(r.At) }),
		CI:            keep(d.CI, func(r CIRow) bool { return in(r.At) }),
		Slots:         keep(d.Slots, func(r SlotHour) bool { return inHour(r.Hour) }),
		Classes:       keep(d.Classes, func(r ClassHour) bool { return inHour(r.Hour) }),
		Interventions: keep(d.Interventions, func(r InterventionRow) bool { return in(r.At) }),
		Arbiter:       keep(d.Arbiter, func(r ArbiterRow) bool { return in(r.At) }),
		RedCauses:     keep(d.RedCauses, func(r RedCauseRow) bool { return in(r.At) }),
		Escapes:       keep(d.Escapes, func(r EscapeRow) bool { return in(r.At) }),
		Autonomy:      keep(d.Autonomy, func(r AutonomyRow) bool { return in(r.At) }),
		DataFrom:      d.DataFrom,
		EscapesFrom:   d.EscapesFrom,
	}
}

// keep returns the rows ok accepts, in order; nil when none.
func keep[T any](rows []T, ok func(T) bool) []T {
	var out []T
	for _, r := range rows {
		if ok(r) {
			out = append(out, r)
		}
	}
	return out
}
