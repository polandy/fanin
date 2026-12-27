package model

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// EventCICancelled records, before the cancel, that fanind stops the CI runs of a head its review sent back; its
	// attrs carry head, runs and attempts (SCENARIOS GH-121).
	EventCICancelled EventType = "ci_cancelled"
	// EventCICancelAccepted records, after the cancel, the runs of a ci_cancelled whose cancel the forge accepted; its
	// attrs carry head, runs and attempts (SCENARIOS GH-124).
	EventCICancelAccepted EventType = "ci_cancel_accepted"
	// EventCIRerun records that fanind started the runs it stopped on a head again; its attr runs names them and
	// stopped_end when their stopped attempt ended; both are absent when no run was started (SCENARIOS GH-123). lost names
	// the stopped runs that ended cancelled and were not started (SCENARIOS GH-124).
	EventCIRerun EventType = "ci_rerun"
)

// AttrRuns is the workflow run ids of a ci_cancelled, ci_cancel_accepted or ci_rerun, written by JoinRunIDs.
const AttrRuns = "runs"

// AttrAttempts is the stopped attempt of each of the runs of a ci_cancelled or ci_cancel_accepted, in their order,
// written by JoinRunIDs.
const AttrAttempts = "attempts"

// AttrLost is the runs of a ci_rerun that ended cancelled and were not started again, written by JoinRunIDs.
const AttrLost = "lost"

// AttrStoppedEnd is when the last stopped attempt of the runs of a ci_rerun ended by the forge's clock, in RFC 3339.
const AttrStoppedEnd = "stopped_end"

func init() {
	AllEventTypes = append(AllEventTypes, EventCICancelled, EventCICancelAccepted, EventCIRerun)
	EventClasses[EventCICancelled] = EventClassState
	EventClasses[EventCICancelAccepted] = EventClassState
	EventClasses[EventCIRerun] = EventClassState
}

// runIDSep separates the ids of AttrRuns.
const runIDSep = ","

// JoinRunIDs is the AttrRuns value of ids.
func JoinRunIDs(ids []int64) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(out, runIDSep)
}

// ParseRunIDs reads an AttrRuns value; an empty one has no ids.
func ParseRunIDs(s string) ([]int64, error) {
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, runIDSep)
	ids := make([]int64, len(parts))
	for i, p := range parts {
		id, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("model: attr %s %q: run id %q: %w", AttrRuns, s, p, err)
		}
		ids[i] = id
	}
	return ids, nil
}
