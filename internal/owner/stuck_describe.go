package owner

import (
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// The descriptions of the stuck options, in the owner's terms; the verbs are filled when the question is built.
const (
	// DescResume describes StuckResume.
	DescResume = "Queue it for a fresh run; a note reaches that run"
	// DescResumePlan describes StuckResume of a plan task, whose planner takes no note.
	DescResumePlan = "Queue it for a fresh run"
	// DescRelease describes StuckRelease with the dead task IDs it waits on.
	DescRelease = "Start it without waiting for %s"
	// DescReleaseDependents describes StuckReleaseDependents with the number of tasks it releases.
	DescReleaseDependents = "Let the %d tasks that wait on this one start without it"
	// DescCancel describes StuckCancel with the number of open tasks that transitively wait on the task.
	DescCancel = "Cancel this task; %d open tasks that wait on it get stuck too"
	// DescCancelAlone describes StuckCancel when no open task waits on the task.
	DescCancelAlone = "Cancel this task; nothing else waits on it"
	// DescCancelUncounted describes StuckCancel where the question is built without a transaction to count in.
	DescCancelUncounted = "Cancel this task; open tasks that wait on it get stuck too"
	// DescRetryGate describes StuckRetryGate.
	DescRetryGate = "Run the gate again on the same head"
	// DescRetryGateDirty describes StuckRetryGate where the worktree holds uncommitted work.
	DescRetryGateDirty = "Run the gate again on the same head, once the worktree is committed or cleaned by hand"
	// DescAdopt describes the adopt option with the PR number.
	DescAdopt = "Make the branch and PR #%d the task's and gate the PR"
	// DescClosePR describes StuckClosePR with the PR number.
	DescClosePR = "Drop PR #%d (close it on the forge) and queue the task again on its own branch"
	// DescMarkDone describes StuckMarkDone.
	DescMarkDone = "Treat it as done without a merge"
	// DescKeepCIHold describes StuckKeepCIHold.
	DescKeepCIHold = "Keep the project on hold until CI is fixed"
	// DescLiftCIHold describes StuckLiftCIHold.
	DescLiftCIHold = "Let the project run although CI is red"
	// DescRequeueCIFix describes StuckRequeueCIFix.
	DescRequeueCIFix = "Queue the CI fix task again with your hint"
	// DescRedirect describes StuckRedirect.
	DescRedirect = "Resume it with your text as the instruction for the next run"
	// DescShip describes StuckShip.
	DescShip = "Start one short run that merges the base, runs the CI mirror, pushes and opens a PR listing what is unfinished"
)

// DirtyTreeMarker leads the detail of a PR whose worktree holds uncommitted work nobody is working on: retry gate
// helps once the tree is clean, cancel would lose the work (SCENARIOS PH-22).
const DirtyTreeMarker = "uncommitted work in the worktree: "

// dirtyFilesShown caps the files a dirty worktree question names.
const dirtyFilesShown = 10

// DirtyTreeDetail is the cause of a DirtyTreeMarker question: the worktree dir, its changed files and whether a merge
// is in progress in it.
func DirtyTreeDetail(dir string, files []string, merging bool) string {
	var has []string
	if n := len(files); n > 0 {
		list := strings.Join(files[:min(n, dirtyFilesShown)], ", ")
		if n > dirtyFilesShown {
			list += fmt.Sprintf(" and %d more", n-dirtyFilesShown)
		}
		has = append(has, "uncommitted changes in "+list)
	}
	if merging {
		has = append(has, "a merge in progress")
	}
	return fmt.Sprintf("%s%s has %s; no worker is working there, so the base was not merged and nothing was changed. "+
		"Commit or discard the work there, then retry the gate", DirtyTreeMarker, dir, strings.Join(has, " and "))
}

// stuckDescriptions maps each stuck option label to its description template.
var stuckDescriptions = map[string]string{
	StuckResume:            DescResume,
	StuckRelease:           DescRelease,
	StuckReleaseDependents: DescReleaseDependents,
	StuckCancel:            DescCancel,
	StuckRetryGate:         DescRetryGate,
	StuckMarkDone:          DescMarkDone,
	StuckKeepCIHold:        DescKeepCIHold,
	StuckLiftCIHold:        DescLiftCIHold,
	StuckRequeueCIFix:      DescRequeueCIFix,
	StuckRedirect:          DescRedirect,
	StuckShip:              DescShip,
}

// stuckFacts are the counts and IDs the option descriptions of one stuck question name.
type stuckFacts struct {
	dead       []string
	dependents int
	waiters    int
	adoptPR    int
	dirtyTree  bool
	plan       bool
}

// describe returns the description of the stuck option label, filled from f.
func (f stuckFacts) describe(label string) string {
	tmpl := stuckDescriptions[label]
	if strings.HasPrefix(label, StuckAdoptPrefix) {
		return fmt.Sprintf(DescAdopt, f.adoptPR)
	}
	switch label {
	case StuckResume:
		if f.plan {
			return DescResumePlan
		}
	case StuckRetryGate:
		if f.dirtyTree {
			return DescRetryGateDirty
		}
	case StuckClosePR:
		return fmt.Sprintf(DescClosePR, f.adoptPR)
	case StuckRelease:
		return fmt.Sprintf(tmpl, strings.Join(f.dead, ", "))
	case StuckReleaseDependents:
		return fmt.Sprintf(tmpl, f.dependents)
	case StuckCancel:
		if f.waiters == 0 {
			return DescCancelAlone
		}
		return fmt.Sprintf(tmpl, f.waiters)
	}
	return tmpl
}

// options returns the options labelled labels, each described from f, and the index of recommend among them.
func (f stuckFacts) options(recommend string, labels ...string) ([]model.Option, int) {
	out := make([]model.Option, 0, len(labels))
	rec := 0
	for i, l := range labels {
		if l == recommend {
			rec = i
		}
		out = append(out, model.Option{Label: l, Description: f.describe(l),
			FreeText: l == StuckRequeueCIFix || l == StuckRedirect})
	}
	return out, rec
}

// RunawayOptions are the options of the question a task parked on a repeated lead asks; the redirect takes text.
func RunawayOptions() []model.Option {
	opts, _ := stuckFacts{}.options(StuckCancel, StuckCancel, StuckRedirect)
	opts[0].Description = DescCancelUncounted
	return opts
}
