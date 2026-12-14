package api

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The query parameters of the targeted reads (SCENARIOS AC-26 to AC-29).
const (
	keyAfter   = "after"
	keyStatus  = "status"
	keyProject = "project"
	keyTask    = "task"
	keyType    = "type"
)

// clampLimit reads a limit parameter: def when raw is empty, at most max with a notice when over it.
func clampLimit(raw string, def, max int) (limit int, notice string, err error) {
	if raw == "" {
		return def, "", nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, "", fmt.Errorf("parameter %s %q is not a page size; pass %s=<n> with 1 <= n <= %d", paramLimit, raw,
			paramLimit, max)
	}
	if n > max {
		return max, fmt.Sprintf("%s %d is over the maximum %d; the page holds at most %d", paramLimit, n, max, max), nil
	}
	return n, "", nil
}

// afterSeq reads the after parameter: an event number, 0 when empty.
func afterSeq(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("parameter %s %q is not an event number; pass %s=<seq> with seq >= 0", keyAfter, raw,
			keyAfter)
	}
	return n, nil
}

// projectFilter checks a project parameter against the configured projects; empty does not filter.
func (s *Server) projectFilter(raw string) error {
	if raw == "" || slices.Contains(s.Projects(), raw) {
		return nil
	}
	return fmt.Errorf("parameter %s %q is no configured project; valid: %s", keyProject, raw,
		strings.Join(s.Projects(), ", "))
}

// openStatus checks a status parameter: an open task state, "" for any.
func openStatus(raw string) (model.TaskState, error) {
	if raw == "" {
		return "", nil
	}
	st := model.TaskState(raw)
	if store.Ended(st) {
		return "", fmt.Errorf("parameter %s %q is an ended state; list ended tasks with %s=%s", keyStatus, raw,
			paramState, raw)
	}
	var open []string
	for _, v := range model.AllTaskStates {
		if !store.Ended(v) {
			open = append(open, string(v))
		}
	}
	if !slices.Contains(open, raw) {
		return "", fmt.Errorf("parameter %s %q is no open task state; valid: %s", keyStatus, raw, strings.Join(open, ", "))
	}
	return st, nil
}

// eventType checks a type parameter against the event types; "" for any.
func eventType(raw string) (model.EventType, error) {
	if raw == "" {
		return "", nil
	}
	t, err := model.ParseEventType(raw)
	if err != nil {
		names := make([]string, 0, len(model.AllEventTypes))
		for _, v := range model.AllEventTypes {
			names = append(names, string(v))
		}
		return "", fmt.Errorf("parameter %s %q is no event type; valid: %s", keyType, raw, strings.Join(names, ", "))
	}
	return t, nil
}
