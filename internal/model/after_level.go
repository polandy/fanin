package model

import (
	"fmt"
	"slices"
	"strings"
)

// AfterLevel is how far a predecessor must have come before an after edge frees its dependent.
type AfterLevel string

// The after levels (SCENARIOS CH-64, CH-95).
const (
	// AfterStarted is the weakest level: the predecessor has started its first run.
	AfterStarted AfterLevel = "started"
	// AfterMerged is the plain level: the predecessor is done.
	AfterMerged AfterLevel = "merged"
	// AfterVerified also needs the predecessor's post-merge hook to have passed.
	AfterVerified AfterLevel = "verified"
)

// AfterLevelSep joins a task ID and its level in an after entry, as in "a1@verified".
const AfterLevelSep = "@"

// HookOutcome is what a merged task's post-merge hook ended with.
type HookOutcome string

// The hook outcomes; only HookPassed lets a verified edge through.
const (
	HookPassed  HookOutcome = "passed"
	HookFailed  HookOutcome = "failed"
	HookUnknown HookOutcome = "unknown"
)

// ParseAfterEntry splits an after entry "<id>[@started|@merged|@verified]" into the task and its level.
func ParseAfterEntry(s string) (TaskID, AfterLevel, error) {
	id, level, found := strings.Cut(s, AfterLevelSep)
	if id == "" {
		return "", "", fmt.Errorf("after entry %q names no task; write <task-id> or <task-id>%s%s", s, AfterLevelSep, AfterVerified)
	}
	switch AfterLevel(level) {
	case "", AfterMerged:
		return TaskID(id), AfterMerged, nil
	case AfterVerified:
		return TaskID(id), AfterVerified, nil
	case AfterStarted:
		return TaskID(id), AfterStarted, nil
	}
	if !found {
		return TaskID(id), AfterMerged, nil
	}
	return "", "", fmt.Errorf("after entry %q has the unknown level %q; use %s, %s or %s", s, level, AfterStarted, AfterMerged,
		AfterVerified)
}

// SplitAfter parses after entries into the task IDs, in order, and the IDs of the verified and of the started ones. The
// strongest level of a task named twice counts.
func SplitAfter(entries []string) (ids, verified, started []TaskID, err error) {
	var merged []TaskID
	for _, e := range entries {
		id, level, err := ParseAfterEntry(e)
		if err != nil {
			return nil, nil, nil, err
		}
		ids = append(ids, id)
		switch level {
		case AfterVerified:
			verified = appendNew(verified, id)
		case AfterStarted:
			started = appendNew(started, id)
		case AfterMerged:
			merged = append(merged, id)
		}
	}
	started = slices.DeleteFunc(started, func(id TaskID) bool {
		return slices.Contains(merged, id) || slices.Contains(verified, id)
	})
	return ids, verified, started, nil
}

func appendNew(ids []TaskID, id TaskID) []TaskID {
	if slices.Contains(ids, id) {
		return ids
	}
	return append(ids, id)
}

// LevelOf is the level t waits for id at.
func (t Task) LevelOf(id TaskID) AfterLevel {
	switch {
	case slices.Contains(t.AfterVerified, id):
		return AfterVerified
	case slices.Contains(t.AfterStarted, id):
		return AfterStarted
	}
	return AfterMerged
}

// NeedsVerified reports whether the after edge to id is at the verified level.
func (t Task) NeedsVerified(id TaskID) bool { return slices.Contains(t.AfterVerified, id) }

// verifiedWait returns why the done predecessor id still keeps t waiting at the verified level; empty when it does not.
func verifiedWait(t Task, id TaskID, in WaitInput) string {
	if !t.NeedsVerified(id) || !in.Done[id] {
		return ""
	}
	switch in.Hooks[id] {
	case HookPassed:
		return ""
	case HookFailed:
		return "is merged, but its post-merge hook failed, so it is not verified"
	}
	return "is merged, but its post-merge hook has not passed, so it is not verified"
}

// HookOutcomeOf is the outcome of task id's post-merge hook from its newest merged, hook_finished and hook_failed
// events: the newest hook end after the newest merge decides, and no end is HookUnknown (SCENARIOS CH-65, CH-66).
func HookOutcomeOf(id TaskID, merged, finished, failed map[TaskID]Event) HookOutcome {
	m, ok := merged[id]
	if !ok {
		return HookUnknown
	}
	f, fin := finished[id]
	x, fail := failed[id]
	switch {
	case fail && x.Seq > m.Seq && (!fin || x.Seq > f.Seq):
		return HookFailed
	case fin && f.Seq > m.Seq:
		return HookPassed
	}
	return HookUnknown
}
