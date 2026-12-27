package gate

import (
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// The parties a gate phase waits on (SCENARIOS GH-84).
const (
	WaitsOnOwner  = "owner"
	WaitsOnWorker = "worker"
	WaitsOnFanin  = "fanin"
	WaitsOnForge  = "forge"
	WaitsOnCI     = "ci"
	WaitsOnReview = "review"
	WaitsOnHold   = "hold"
	WaitsOnTurn   = "merge_turn"
)

// AllWaitsOn lists every party a phase waits on.
var AllWaitsOn = []string{WaitsOnOwner, WaitsOnWorker, WaitsOnFanin, WaitsOnForge, WaitsOnCI, WaitsOnReview,
	WaitsOnHold, WaitsOnTurn}

// The limits of a gate sentence.
const (
	// shortHead is how many characters of a head a sentence shows.
	shortHead = 7
	// namesShown is how many open or failed checks a sentence names before it counts the rest.
	namesShown = 3
)

// adoptedMarks are the description parts of a ready fanin/review status that no review run of the head posted:
// the base-merge carry, the review_skip_paths skip and the owner's acceptance (internal/review).
var adoptedMarks = []string{"only merges the base into head", "no review run", "no new review"}

// ReviewAdopted reports whether a ready fanin/review description was posted without a review run of its head.
func ReviewAdopted(desc string) bool {
	return slices.ContainsFunc(adoptedMarks, func(m string) bool { return strings.Contains(desc, m) })
}

// NewReading is what one gate read of pr with the answer res says about the head's conditions (SCENARIOS GH-84).
// reviewing marks a fanin review run in flight on the head, catchingUp a base merge in flight.
func NewReading(pr forge.PR, res Result, base string, reviewing, catchingUp bool) model.GateReading {
	r := model.GateReading{Head: pr.HeadSHA, BaseBranch: base, Base: model.GateBaseUnknown}
	if r.Head == "" {
		r.Head = res.Head
	}
	var review *forge.Check
	var ci []forge.Check
	pr.Checks = OwnChecks(pr.Checks)
	for i, c := range pr.Checks {
		switch {
		case c.Name == ReviewContext && !c.Expected:
			if review == nil || c.UpdatedAt.After(review.UpdatedAt) {
				review = &pr.Checks[i]
			}
		case c.Name != ReviewContext:
			ci = append(ci, c)
		}
	}
	if review != nil && Unmarked(*review) {
		review = nil
	}
	ciOf(&r, forge.LatestPerCheck(ci), res)
	r.Review = reviewOf(review, reviewing)
	switch {
	case pr.Mergeable == forge.MergeableConflicted || res.Cause == CauseConflict:
		r.Base = model.GateBaseConflict
	case res.Cause == CauseBehind || catchingUp:
		r.Base, r.Behind = model.GateBaseBehind, res.Behind
	case pr.Mergeable == forge.MergeableYes:
		r.Base = model.GateBaseUpToDate
	}
	return r
}

// ciOf sets the CI condition of r from the latest check of each name and the gate's answer res: a sticky CI red
// stays red, unposted required checks and a verify run still to come count as open. Full checks that are neither green
// nor failed are named in FullMissing only (SCENARIOS GH-120).
func ciOf(r *model.GateReading, checks []forge.Check, res Result) {
	r.FullMissing = res.FullMissing
	for _, c := range checks {
		if setAside(res.FullChecks, c) {
			continue
		}
		r.Total++
		switch {
		case c.State == forge.CheckPending:
			r.Open = append(r.Open, c.Name)
			countOpen(r, c)
			if !c.UpdatedAt.IsZero() && (r.CIStarted.IsZero() || c.UpdatedAt.Before(r.CIStarted)) {
				r.CIStarted = c.UpdatedAt
			}
		case failed(c.State):
			r.Failed = append(r.Failed, c.Name)
		default:
			r.Green++
		}
	}
	for _, n := range res.Unposted {
		if !slices.Contains(r.Open, n) {
			r.Open = append(r.Open, n)
			r.Total++
		}
	}
	if res.Cause == CauseNoVerify && !slices.Contains(r.Open, VerifyContext) {
		r.Open = append(r.Open, VerifyContext)
	}
	if res.Verdict == Red && res.Cause == CauseCI && len(r.Failed) == 0 {
		r.Failed = slices.Clone(res.Failed)
		if len(r.Failed) == 0 {
			r.Failed = []string{strings.Join(res.Reasons, "; ")}
		}
	}
	switch {
	case len(r.Failed) > 0:
		r.CI = model.GateCIRed
	case len(r.Open) > 0:
		r.CI = model.GateCIRunning
	case r.Total == 0:
		r.CI = model.GateCINone
	default:
		r.CI = model.GateCIGreen
	}
}

// countOpen counts the pending check c as queued for a runner or running; an unposted required check is neither.
func countOpen(r *model.GateReading, c forge.Check) {
	switch {
	case c.Expected:
	case c.Queued:
		r.Queued++
	default:
		r.Running++
	}
}

// reviewOf is the review condition of the newest fanin/review status of the head.
func reviewOf(review *forge.Check, reviewing bool) model.GateReview {
	switch {
	case reviewing:
		return model.GateReviewRuns
	case review == nil:
		return model.GateReviewNone
	case review.State == forge.CheckPending:
		return model.GateReviewRuns
	case review.State == forge.CheckSuccess && ReviewAdopted(review.Description):
		return model.GateReviewAdopted
	case review.State == forge.CheckSuccess:
		return model.GateReviewReady
	case review.State == forge.CheckFailure:
		return model.GateReviewNotReady
	}
	return model.GateReviewUnknown
}

// UnreadableReading is the reading of a gate read that failed with err: every condition is unknown, the head of the
// reading before stays (SCENARIOS GH-88).
func UnreadableReading(prev model.GateReading, err error) model.GateReading {
	msg := "no answer"
	if err != nil {
		msg = err.Error()
	}
	return model.GateReading{Head: prev.Head, BaseBranch: prev.BaseBranch, Unreadable: true, Error: msg,
		Base: model.GateBaseUnknown, CI: model.GateCIUnknown, Review: model.GateReviewUnknown}
}

// Facts is what the daemon knows of one gating task beyond its stored reading (SCENARIOS GH-85).
type Facts struct {
	PR int
	// Read is false when no gate read of the task is stored yet.
	Read    bool
	Reading model.GateReading
	// ReadPhase and ReadSince are the stored phase of the reading and since when it holds.
	ReadPhase model.GatePhase
	ReadSince time.Time
	// Undriven is the detail of an open undriven episode; empty when the task has a driver.
	Undriven      string
	UndrivenSince time.Time
	// Go marks a green PR that waits for the owner's go; Question is the text of an open owner question.
	Go       bool
	Question string
	GoSince  time.Time
	// Held is the reason of a hold that stops the merge; empty when none.
	Held      string
	HeldSince time.Time
	// Turn is the merge turn: Position counts from 1 in the project's merge line, Ahead names the task before.
	Turn      model.GateTurn
	Position  int
	Ahead     string
	TurnSince time.Time
	// Usual is the median time of the project's green CI runs; 0 without history.
	Usual time.Duration
	Now   time.Time
}

// PhaseOf is the one phase of f by the fixed precedence of model.AllGatePhases. A reading that is missing or
// unreadable, or whose CI or review is unknown, is never a phase past unreadable (SCENARIOS GH-85, GH-88, GH-89).
func PhaseOf(f Facts) model.GatePhase {
	r := f.Reading
	switch {
	case f.Undriven != "":
		return model.GatePhaseUndriven
	case f.Go || f.Question != "":
		return model.GatePhaseGo
	case !f.Read || r.Unreadable || r.CI == model.GateCIUnknown || r.CI == "" || r.Review == model.GateReviewUnknown ||
		r.Review == "":
		return model.GatePhaseUnreadable
	case r.CI == model.GateCIRed || r.Base == model.GateBaseConflict || r.Review == model.GateReviewNotReady:
		return model.GatePhaseFixing
	case r.Base == model.GateBaseBehind:
		return model.GatePhaseCatchUp
	case r.CI == model.GateCIRunning:
		return model.GatePhaseCI
	case r.Review == model.GateReviewRuns || r.Review == model.GateReviewNone:
		return model.GatePhaseReview
	case f.Held != "":
		return model.GatePhaseHeld
	case f.Turn == model.GateTurnQueued:
		return model.GatePhaseTurn
	case len(r.FullMissing) > 0:
		return model.GatePhaseCI
	}
	return model.GatePhaseMerging
}

// ReadingPhase is the phase a stored reading gives on its own, without the facts only the API reads.
func ReadingPhase(r model.GateReading) model.GatePhase {
	return PhaseOf(Facts{Read: true, Reading: r})
}

// View is the gate object of one gating task: its phase in a word and a sentence, what it waits on and since when.
type View struct {
	Phase    model.GatePhase
	Word     string
	Sentence string
	WaitsOn  string
	Since    time.Time
	// ETA is when CI is usually green; zero without history or once that time is past.
	ETA time.Time
}

// The CI history an ETA needs (SCENARIOS GH-90).
const (
	// UsualHeads is how many of the newest green heads of a project the usual CI time is taken from.
	UsualHeads = 20
	// UsualMinHeads is how many green heads a project needs before a gate shows an ETA.
	UsualMinHeads = 3
)

// Usual is the median of spans, the CI times of a project's green heads; 0 with fewer than UsualMinHeads.
func Usual(spans []time.Duration) time.Duration {
	if len(spans) < UsualMinHeads {
		return 0
	}
	s := slices.Clone(spans)
	slices.Sort(s)
	return s[len(s)/2]
}
