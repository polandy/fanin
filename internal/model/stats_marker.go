package model

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Errors of the change markers and the compare; the API answers each with 400.
var (
	ErrUnknownMarkerKind = errors.New("stats: unknown marker kind")
	ErrMarkerNotElapsed  = errors.New("stats: marker has no time after it yet")
)

// MarkerKind says what made a marker.
type MarkerKind string

// The marker kinds.
const (
	// MarkerRelease is a new fanin build.
	MarkerRelease MarkerKind = "release"
	// MarkerConfig is a change of a config key that steers behaviour.
	MarkerConfig MarkerKind = "config"
	// MarkerManual is a marker the owner set by hand.
	MarkerManual MarkerKind = "manual"
)

// MarkerKinds lists every kind in the order the API documents them.
var MarkerKinds = []MarkerKind{MarkerRelease, MarkerConfig, MarkerManual}

// MaxMarkerLabel is the longest label in bytes; the store and the API refuse more.
const MaxMarkerLabel = 200

// Marker is a point in time a before/after compare can be made around (SCENARIOS SF-38).
type Marker struct {
	ID    int64
	At    time.Time
	Kind  MarkerKind
	Label string
}

// ParseMarkerKind reads a kind; empty is manual.
func ParseMarkerKind(s string) (MarkerKind, error) {
	if s == "" {
		return MarkerManual, nil
	}
	if k := MarkerKind(s); slices.Contains(MarkerKinds, k) {
		return k, nil
	}
	names := make([]string, len(MarkerKinds))
	for i, k := range MarkerKinds {
		names[i] = string(k)
	}
	return "", fmt.Errorf("%w %q; use one of %s", ErrUnknownMarkerKind, s, strings.Join(names, ", "))
}

// ParseCompareSpan reads the compare window: one of the fixed ranges but today; empty is 7d.
func ParseCompareSpan(s string) (time.Duration, error) {
	r, err := ParseRange(s)
	if err != nil || r == RangeToday {
		return 0, fmt.Errorf("%w %q; use one of %s", ErrUnknownRange, s, joinSpans())
	}
	return rangeSpan[r], nil
}

func joinSpans() string {
	var out []string
	for _, r := range Ranges {
		if r != RangeToday {
			out = append(out, string(r))
		}
	}
	return strings.Join(out, ", ")
}

// CompareWindows returns the windows before and after at, both as long as span; a marker younger than span shrinks both
// to the time since it so the sides stay equal. A marker at or after now has no time after it.
func CompareWindows(at, now time.Time, span time.Duration) (before, after Window, err error) {
	at = at.UTC()
	if !now.After(at) {
		return Window{}, Window{}, fmt.Errorf("%w: the marker is at %s, not before now %s; compare once it has run for a while",
			ErrMarkerNotElapsed, at.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	span = min(span, now.Sub(at))
	return Window{From: at.Add(-span), To: at}, Window{From: at, To: at.Add(span)}, nil
}

// Delta is one measure on both sides of a marker.
type Delta struct {
	Measure       Measure
	Before, After Value
	// Change is (after - before) / |before|; nil when a side has no value or before is 0.
	Change *float64
	// TooLittleData is set when a side has no value or fewer samples than the minimum; it carries no Change.
	TooLittleData bool
}

// CompareMeasure computes m over both windows of d.
func CompareMeasure(m Measure, d Data, before, after Window, minSample int) Delta {
	out := Delta{Measure: m, Before: Compute(m, d, before.Whole()), After: Compute(m, d, after.Whole())}
	out.TooLittleData = out.Before.Value == nil || out.After.Value == nil || out.Before.Samples < minSample ||
		out.After.Samples < minSample
	if !out.TooLittleData && *out.Before.Value != 0 {
		out.Change = ptr((*out.After.Value - *out.Before.Value) / absFloat(*out.Before.Value))
	}
	return out
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// MixEntry is how many tasks of a project finished on each side of the marker.
type MixEntry struct {
	Project       string
	Before, After int
}

// ProjectMix counts the finished tasks per project on both sides, by project name.
func ProjectMix(d Data, before, after Window) []MixEntry {
	byProject := map[string]*MixEntry{}
	for _, t := range d.Tasks {
		inB, inA := before.Contains(t.FinishedAt), after.Contains(t.FinishedAt)
		if !inB && !inA {
			continue
		}
		e := byProject[t.Project]
		if e == nil {
			e = &MixEntry{Project: t.Project}
			byProject[t.Project] = e
		}
		if inB {
			e.Before++
		} else {
			e.After++
		}
	}
	out := make([]MixEntry, 0, len(byProject))
	for _, e := range byProject {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}
