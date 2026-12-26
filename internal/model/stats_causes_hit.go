package model

import (
	"slices"
	"strings"
	"time"
)

// CauseHit is one event of a task that counts in the recurring costs: a cost (Key) or a gate verdict (Gated).
type CauseHit struct {
	Seq     int64
	Project string
	Key     string
	Gated   bool
	At      time.Time
}

// CauseHits picks the events of one task the recurring costs count; a learn or learn-fix task has none.
func CauseHits(labels []string, events []Event) []CauseHit {
	if slices.Contains(labels, LabelLearn) || slices.Contains(labels, LabelLearnFix) {
		return nil
	}
	var out []CauseHit
	for _, ev := range events {
		key, ok := CauseKeyOf(ev)
		if gated := ev.Type == EventGateVerdict; ok || gated {
			out = append(out, CauseHit{Seq: ev.Seq, Project: ev.Project, Key: key, Gated: gated, At: ev.At})
		}
	}
	return out
}

// CauseProject is the distinct tasks of one project behind a recurring cost.
type CauseProject struct {
	Project string
	Tasks   int
}

// CauseEvent is one event behind a recurring cost: its task, time and question text or owner command.
type CauseEvent struct {
	TaskID TaskID
	At     time.Time
	Text   string
}

// IsOwnerCause reports whether key counts an owner_intervened kind.
func IsOwnerCause(key string) bool { return strings.HasPrefix(key, causeOwner) }
