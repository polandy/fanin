package model

import (
	"cmp"
	"time"
)

// The autopilot measures (SCENARIOS AU-40).
const (
	// MeasureAutoAnswers counts the questions fanin answered itself.
	MeasureAutoAnswers Measure = "auto_answers"
	// MeasureAutoRefusals counts the open questions fanin left to the owner.
	MeasureAutoRefusals Measure = "auto_refusals"
	// MeasureOwnerWait is the mean wait of a real question someone other than fanin answered.
	MeasureOwnerWait Measure = "owner_wait"
)

// LimitNone is the limit key of a refusal that hit no limit.
const LimitNone = "none"

// autonomyOther is the key of an event without the typed attr.
const autonomyOther = string(StopClassOther)

// autonomy marks the autopilot measures.
func (m Measure) autonomy() bool {
	return m == MeasureAutoAnswers || m == MeasureAutoRefusals || m == MeasureOwnerWait
}

// AutonomyRow is one automatic answer, one automatic refusal or one ended owner wait.
type AutonomyRow struct {
	TaskID  TaskID
	Project string
	Measure Measure
	// Class is the stop class key; Limit is the limit key of a refusal, else empty.
	Class, Limit string
	// Seconds is the wait of an owner wait, else 0.
	Seconds float64
	At      time.Time
}

// AutonomyRows reads the rows of the autopilot measures from events, each task's in sequence order. Class and limit
// come from the typed attrs only.
func AutonomyRows(events []Event) []AutonomyRow {
	var out []AutonomyRow
	open := map[TaskID][]openQuestion{}
	row := func(ev Event, m Measure) AutonomyRow {
		return AutonomyRow{TaskID: ev.TaskID, Project: ev.Project, Measure: m,
			Class: cmp.Or(ev.Attrs[AttrClass], autonomyOther), At: ev.At}
	}
	for _, ev := range events {
		switch ev.Type {
		case EventAutoAnswered:
			out = append(out, row(ev, MeasureAutoAnswers))
		case EventAutoRefused:
			// A rule without a class is a scope refusal of fanind's own rules (SC-46).
			if ev.Attrs[AttrRule] != "" && ev.Attrs[AttrClass] == "" {
				continue
			}
			r := row(ev, MeasureAutoRefusals)
			r.Limit = refusalLimit(ev)
			out = append(out, r)
		case EventQuestionAsked:
			class := QuestionClass(ev.Attrs[AttrKind])
			if class == "" {
				class = legacyQuestionClass(ev)
			}
			open[ev.TaskID] = append(open[ev.TaskID], openQuestion{ev.At, class, ev.Attrs[AttrQuestion]})
		case EventQuestionAnswered:
			rest, wait, real := closeQuestion(ev, open[ev.TaskID])
			open[ev.TaskID] = rest
			if real && Answerer(ev.Attrs[AttrAnsweredBy]) != AnswererAuto {
				r := row(ev, MeasureOwnerWait)
				r.Seconds = wait.Seconds()
				out = append(out, r)
			}
		}
	}
	return out
}

// refusalLimit is the limit key of an auto_refused event.
func refusalLimit(ev Event) string {
	if ev.Attrs[AttrClass] == "" {
		return cmp.Or(ev.Attrs[AttrLimit], autonomyOther)
	}
	return cmp.Or(ev.Attrs[AttrLimit], LimitNone)
}

// computeAutonomy counts the rows of m in the scope, or takes the mean wait for MeasureOwnerWait.
func computeAutonomy(m Measure, rows []AutonomyRow, sc Scope) Value {
	var waits []float64
	for _, r := range rows {
		if r.Measure == m && sc.has(r.At) {
			waits = append(waits, r.Seconds)
		}
	}
	n := len(waits)
	v := Value{Samples: n, Coverage: ratio(n, n)}
	if m == MeasureOwnerWait {
		v.Value = mean(waits)
	} else {
		v.Value = ptr(float64(n))
	}
	return v
}

// autonomyKey is the group of r under by, which is class or limit.
func autonomyKey(r AutonomyRow, by Dimension) string {
	if by == DimLimit {
		return r.Limit
	}
	return r.Class
}

// forEachAutonomy calls add with every row.
func forEachAutonomy(rows []AutonomyRow, add func(AutonomyRow)) {
	for _, r := range rows {
		add(r)
	}
}
