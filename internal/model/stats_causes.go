package model

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
)

// LabelLearnFix marks a task that fixes what a learn task found; like LabelLearn it counts in no recurring cost.
const LabelLearnFix = "learn-fix"

// AttrAnswer is the option a question_answered chose, as AnswerSlug, or AnswerText (SCENARIOS EA-16).
const AttrAnswer = "answer"

// The statuses of a recurring cost next to StatusRegressed and StatusTooLittleData.
const (
	StatusImproved Status = "improved"
	StatusSteady   Status = "steady"
)

// The recurring cost table (SCENARIOS SF-89, SF-90).
const (
	MaxCauseRows = 30
	causeRed     = "red:"
	causeOwner   = "owner:"
	causeAnswer  = "answer:"
	causeNone    = "none"
	// AnswerText is the answer attr of a free-text answer.
	AnswerText    = "text"
	maxAnswerSlug = 40
	ratePer       = 100
)

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// AnswerSlug is the answer attr of the chosen option label (SCENARIOS EA-16).
func AnswerSlug(label string) string {
	s := strings.Trim(notSlug.ReplaceAllString(strings.ToLower(label), "-"), "-")
	if s == "" {
		return AnswerText
	}
	return s[:min(len(s), maxAnswerSlug)]
}

// IsOwnerCause reports whether key counts an owner_intervened kind.
func IsOwnerCause(key string) bool { return strings.HasPrefix(key, causeOwner) }

// CauseKeyOf is the recurring cost an event counts for; ok is false for an event that counts for none.
func CauseKeyOf(ev Event) (string, bool) {
	switch ev.Type {
	case EventGateVerdict:
		if c, ok := RedCauseOf(ev); ok && c != RedInfra {
			return causeRed + string(c), true
		}
	case EventOwnerIntervened:
		if k := ev.Attrs[AttrKind]; k != "" {
			return causeOwner + k, true
		}
	case EventQuestionAnswered:
		if a := ev.Attrs[AttrAnswer]; a != "" {
			return causeAnswer + cmp.Or(ev.Attrs[AttrCause], causeNone) + ":" + a, true
		}
	}
	return "", false
}

// CauseCount is one key's distinct tasks and events in a window.
type CauseCount struct {
	Key           string
	Tasks, Events int
}

// CauseStats is what the store reads of one window.
type CauseStats struct {
	Counts []CauseCount
	// Gated is the number of distinct tasks with a gate verdict in the window.
	Gated int
	// Oldest is from when the counts are complete, AnswersFrom the oldest counted answer; zero without one.
	Oldest, AnswersFrom time.Time
}

// CauseRow is one recurring cost of a window against the window before; a rate is nil without a gated task.
type CauseRow struct {
	Key       string
	Tasks     int
	Rate      *float64
	PrevTasks int
	PrevRate  *float64
	Status    Status
}

// CauseRows joins the counts of window w (cur) and w.Previous() (prev) into at most MaxCauseRows rows, most tasks
// of w first, then by key, each judged by t's regression rule.
func CauseRows(cur, prev CauseStats, w Window, t Targets) []CauseRow {
	before := map[string]int{}
	for _, c := range prev.Counts {
		before[c.Key] = c.Tasks
	}
	now := map[string]int{}
	for _, c := range cur.Counts {
		now[c.Key] = c.Tasks
	}
	for k := range before {
		now[k] += 0
	}
	rows := make([]CauseRow, 0, len(now))
	for k, n := range now {
		rows = append(rows, CauseRow{Key: k, Tasks: n, Rate: causeRate(n, cur.Gated), PrevTasks: before[k],
			PrevRate: causeRate(before[k], prev.Gated)})
	}
	slices.SortFunc(rows, func(a, b CauseRow) int {
		return cmp.Or(cmp.Compare(b.Tasks, a.Tasks), strings.Compare(a.Key, b.Key))
	})
	rows = rows[:min(len(rows), MaxCauseRows)]
	from := w.Previous().From
	for i, r := range rows {
		incomplete := from.Before(cur.Oldest) || strings.HasPrefix(r.Key, causeAnswer) && from.Before(cur.AnswersFrom)
		rows[i].Status = t.causeStatus(Value{Value: r.Rate, Samples: cur.Gated},
			Value{Value: r.PrevRate, Samples: prev.Gated}, incomplete)
	}
	return rows
}

func causeRate(tasks, gated int) *float64 {
	if gated == 0 {
		return nil
	}
	return ptr(float64(tasks) * ratePer / float64(gated))
}

func (t Targets) causeStatus(cur, prev Value, incomplete bool) Status {
	// A rate has no target, so Assess would not judge it; more is worse.
	c := t.change(cur, prev)
	switch {
	case incomplete || cur.Value == nil || cur.Samples < t.Regression.MinSample || prev.Samples < t.Regression.MinSample:
		return StatusTooLittleData
	case c != nil && *c > t.Regression.Relative:
		return StatusRegressed
	case c != nil && -*c > t.Regression.Relative:
		return StatusImproved
	}
	return StatusSteady
}
