package forge

import (
	"strconv"
	"strings"
)

// unexpandedExpr marks a check name whose workflow expression was never expanded.
const unexpandedExpr = "${{"

// LatestPerCheck keeps one run per check, kind, workflow and name (see SCENARIOS GH-24, GH-25, GH-27):
// the run that completed last wins (an unfinished run: the one that started last), so a cancelled
// run is dropped only when a newer run exists; runs without a start time fall back to a cancelled run replacing
// nothing, an unfinished run beating a finished one, then the newest finish.
// A cancelled check with an unexpanded name is dropped when its workflow has a newer run (see SCENARIOS GH-102).
// Expected checks and the order of the first sighting of each name are kept.
func LatestPerCheck(checks []Check) []Check {
	best := make(map[string]int, len(checks))
	key := func(c Check) string { return strconv.FormatBool(c.CheckRun) + "\x00" + c.Workflow + "\x00" + c.Name }
	newestRun := make(map[string]int64)
	for _, c := range checks {
		newestRun[c.Workflow] = max(newestRun[c.Workflow], c.RunID)
	}
	for i, c := range checks {
		if c.Expected || neverExpanded(c, newestRun[c.Workflow]) {
			continue
		}
		j, seen := best[key(c)]
		if !seen || supersedes(c, checks[j]) {
			best[key(c)] = i
		}
	}
	out := make([]Check, 0, len(best))
	for i, c := range checks {
		if j, kept := best[key(c)]; c.Expected || kept && j == i {
			out = append(out, c)
		}
	}
	return out
}

// neverExpanded reports whether c is the cancelled placeholder of a matrix job that a newer run replaced.
func neverExpanded(c Check, newestRun int64) bool {
	return c.State == CheckCancelled && strings.Contains(c.Name, unexpandedExpr) && c.RunID != 0 && c.RunID < newestRun
}

// supersedes reports whether run a replaces run b of the same check: the later start wins; without both start
// times an unfinished run replaces a finished one (a queued run has no time) and a cancelled run replaces nothing.
func supersedes(a, b Check) bool {
	if !a.StartedAt.IsZero() && !b.StartedAt.IsZero() {
		if a.State != CheckPending && b.State != CheckPending {
			return !a.UpdatedAt.Before(b.UpdatedAt)
		}
		return !a.StartedAt.Before(b.StartedAt)
	}
	if cancelled := a.State == CheckCancelled; cancelled != (b.State == CheckCancelled) {
		return !cancelled
	}
	if unfinished := a.State == CheckPending; unfinished != (b.State == CheckPending) {
		return unfinished
	}
	return !a.UpdatedAt.Before(b.UpdatedAt)
}
