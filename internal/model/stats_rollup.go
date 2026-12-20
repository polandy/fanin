package model

import (
	"slices"
	"strings"
	"time"
)

// Retention of the derived layer (owner decision of 2026-12-02).
const (
	// FactsRetention is how long task and run facts are kept.
	FactsRetention = 400 * 24 * time.Hour
	// HourlyRetention is how long stats_hourly and slot_hourly keep hours; older ones are folded into days.
	HourlyRetention = 90 * 24 * time.Hour
	// RawLedgerSpan is how far back the stats read ledger rows; older tokens come from the rollup (SCENARIOS SF-54).
	RawLedgerSpan = 30 * 24 * time.Hour
	// Day is the width of a compacted bucket; days start at midnight UTC.
	Day = 24 * time.Hour
)

// The metrics of the rollup tables.
const (
	// MetricFinished counts finished tasks by outcome.
	MetricFinished = "finished"
	// MetricZeroTouch is the zero-touch merges (sum) among the merges (count).
	MetricZeroTouch = "zero_touch"
	// MetricNudges sums the nudges by kind; count is the tasks that carried them.
	MetricNudges = "nudges"
	// MetricQuestions sums the owner questions by class (real or artefact); count is the tasks that asked.
	MetricQuestions = "questions"
	// MetricRedGates sums red gate verdicts; count is the tasks that had one.
	MetricRedGates = "red_gates"
	// MetricTokens sums billable tokens by model; count is the ledger rows.
	MetricTokens = "tokens"
	// MetricSlotBusy, MetricSlotAvailable and MetricSlotUnreachable sum slot-seconds by host.
	MetricSlotBusy        = "slot_busy"
	MetricSlotAvailable   = "slot_available"
	MetricSlotUnreachable = "slot_unreachable"
	// MetricSlotHeld sums the slot-seconds a project's runs held, by slot class (SCENARIOS SF-33).
	MetricSlotHeld = "slot_held"
	// MetricTokensKind sums the raw tokens of every ledger row by model and kind (KindDimension); count is the rows.
	MetricTokensKind = "tokens_kind"
	// MetricTokensUnpriced sums the raw tokens of the unpriced ledger rows by model and kind.
	MetricTokensUnpriced = "tokens_unpriced"
	// MetricUSDEq sums the list-price equivalent of the priced ledger rows by model, in micro-USD; count is the rows.
	MetricUSDEq = "usd_eq"
)

// MicroUSD is the rollup's unit of USD: each row's usd_eq rounds to it before it is summed.
const MicroUSD = 1e6

// Question classes as dimensions of MetricQuestions.
const (
	DimReal     = "real"
	DimArtefact = "artefact"
)

// RollupRow is one bucket (an hour or a day, starting at Start in UTC) of one metric.
type RollupRow struct {
	Start time.Time
	// Project is empty for the host slot metrics, which belong to a host.
	Project, Metric, Dimension string
	Sum, Count                 int64
}

// TokenAt is the tokens of one ledger row, its list-price equivalent (nil when unpriced) and the time it was last
// booked.
type TokenAt struct {
	Project, Model string
	At             time.Time
	Count          TokenCount
	USD            *float64
}

// RollupInput is everything Rollup reads.
type RollupInput struct {
	Tasks   []TaskFacts
	Tokens  []TokenAt
	Slots   []SlotHour
	Classes []ClassHour
}

type rollupKey struct {
	start                      time.Time
	project, metric, dimension string
}

// Rollup sums the input into hourly rows from the hour of from on (SCENARIOS SF-13), ordered by hour, project,
// metric and dimension. A task counts in the hour it finished, tokens and slot seconds in the hour they accrued;
// open tasks count nowhere. It is a pure function: the same input gives the same rows.
func Rollup(in RollupInput, from time.Time) []RollupRow {
	from = from.Truncate(time.Hour)
	acc := map[rollupKey]*RollupRow{}
	add := func(at time.Time, project, metric, dim string, sum, count int64) {
		h := at.Truncate(time.Hour)
		if h.Before(from) {
			return
		}
		k := rollupKey{h, project, metric, dim}
		r := acc[k]
		if r == nil {
			r = &RollupRow{Start: h, Project: project, Metric: metric, Dimension: dim}
			acc[k] = r
		}
		r.Sum += sum
		r.Count += count
	}
	for _, f := range in.Tasks {
		if f.FinishedAt.IsZero() {
			continue
		}
		at, p := f.FinishedAt, f.Project
		add(at, p, MetricFinished, string(f.Outcome), 1, 1)
		if f.Outcome == OutcomeMerged {
			var zt int64
			if f.ZeroTouch {
				zt = 1
			}
			add(at, p, MetricZeroTouch, "", zt, 1)
		}
		for kind, n := range f.Nudges {
			add(at, p, MetricNudges, kind, int64(n), 1)
		}
		if f.RealQuestions > 0 {
			add(at, p, MetricQuestions, DimReal, int64(f.RealQuestions), 1)
		}
		if f.ArtefactQuestions > 0 {
			add(at, p, MetricQuestions, DimArtefact, int64(f.ArtefactQuestions), 1)
		}
		if f.RedGates > 0 {
			add(at, p, MetricRedGates, "", int64(f.RedGates), 1)
		}
	}
	for _, t := range in.Tokens {
		add(t.At, t.Project, MetricTokens, t.Model, t.Count.Billable(), 1)
		for _, k := range TokenKinds {
			n := k.Of(t.Count)
			if n == 0 {
				continue
			}
			add(t.At, t.Project, MetricTokensKind, KindDimension(t.Model, k), n, 1)
			if t.USD == nil {
				add(t.At, t.Project, MetricTokensUnpriced, KindDimension(t.Model, k), n, 1)
			}
		}
		if t.USD != nil {
			add(t.At, t.Project, MetricUSDEq, t.Model, ToMicroUSD(*t.USD), 1)
		}
	}
	for _, s := range in.Slots {
		add(s.Hour, "", MetricSlotBusy, s.Host, s.Busy, 1)
		add(s.Hour, "", MetricSlotAvailable, s.Host, s.Available, 1)
		if s.Unreachable > 0 {
			add(s.Hour, "", MetricSlotUnreachable, s.Host, s.Unreachable, 1)
		}
	}
	for _, c := range in.Classes {
		add(c.Hour, c.Project, MetricSlotHeld, string(c.Class), c.Busy, 1)
	}
	out := make([]RollupRow, 0, len(acc))
	for _, r := range acc {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b RollupRow) int {
		if c := a.Start.Compare(b.Start); c != 0 {
			return c
		}
		return cmpStrings(a.Project, b.Project, a.Metric, b.Metric, a.Dimension, b.Dimension)
	})
	return out
}

// cmpStrings compares pairs of strings in order: a1 with b1, then a2 with b2, and so on.
func cmpStrings(pairs ...string) int {
	for i := 0; i+1 < len(pairs); i += 2 {
		if c := strings.Compare(pairs[i], pairs[i+1]); c != 0 {
			return c
		}
	}
	return 0
}
