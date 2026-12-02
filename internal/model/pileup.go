package model

import (
	"cmp"
	"fmt"
)

// OpenPR is a PR that a started, unmerged task of a project holds open (see SCENARIOS CH-8).
type OpenPR struct {
	Task   TaskID
	PR     int
	Branch string
}

// PileUpRule is the rule a capped task's reason ends in.
const PileUpRule = "one open PR per project"

// Reason says why a task waits behind o, for the board and the overview.
func (o OpenPR) Reason() string {
	return fmt.Sprintf("waits on open PR #%d of %s: %s", o.PR, o.Task, PileUpRule)
}

// HeldPR returns the PR task t holds open: the newest done_pr its runs report, else the PR it continues once it has
// a run. A done, canceled or merging task holds none, nor does a task that never started.
func HeldPR(t Task, runs []Run) (OpenPR, bool) {
	if t.State.Terminal() || t.State == TaskPostMerge || len(runs) == 0 {
		return OpenPR{}, false
	}
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i].Result; r != nil && r.Kind == ResultDonePR && r.PR > 0 {
			return OpenPR{Task: t.ID, PR: r.PR, Branch: cmp.Or(runs[i].Branch, r.Branch)}, true
		}
	}
	if t.PR > 0 {
		return OpenPR{Task: t.ID, PR: t.PR, Branch: t.Branch}, true
	}
	return OpenPR{}, false
}

// PileUp returns the open PR that keeps ready task t from starting, so a project has at most one open fanin PR
// (SCENARIOS CH-8). A plan task, a stack (a task with after waits) and a task that continues an open PR (its own,
// or one it names by PR or branch) start anyway.
func PileUp(t Task, open []OpenPR) (OpenPR, bool) {
	if len(open) == 0 || t.Shape == ShapePlan || len(t.After) > 0 {
		return OpenPR{}, false
	}
	for _, o := range open {
		if o.Task == t.ID || (t.PR > 0 && t.PR == o.PR) || (t.Branch != "" && t.Branch == o.Branch) {
			return OpenPR{}, false
		}
	}
	return open[0], true
}
