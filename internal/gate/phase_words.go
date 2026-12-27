package gate

import (
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// phaseWords are the words of the phases.
var phaseWords = map[model.GatePhase]string{
	model.GatePhaseUndriven:   "Nothing drives this",
	model.GatePhaseGo:         "Waits for your go",
	model.GatePhaseUnreadable: "Gate unreadable",
	model.GatePhaseFixing:     "Being fixed",
	model.GatePhaseCatchUp:    "Catching up with main",
	model.GatePhaseCI:         "CI runs",
	model.GatePhaseReview:     "Review runs",
	model.GatePhaseHeld:       "Held",
	model.GatePhaseTurn:       "Waits for merge turn",
	model.GatePhaseMerging:    "Merging",
}

// Word is the word of phase p.
func Word(p model.GatePhase) string { return phaseWords[p] }

// ViewOf is the gate object of f (SCENARIOS GH-84, GH-90).
func ViewOf(f Facts) View {
	p := PhaseOf(f)
	v := View{Phase: p, Word: phaseWords[p], Since: sinceOf(f, p)}
	v.Sentence, v.WaitsOn = sentence(f, p)
	if p == model.GatePhaseCI {
		var note string
		v.ETA, note = eta(f)
		v.Sentence += note
	}
	return v
}

// sinceOf is when phase p began: the time of the fact that set it, else the stored phase's start.
func sinceOf(f Facts, p model.GatePhase) time.Time {
	switch p {
	case model.GatePhaseUndriven:
		return f.UndrivenSince
	case model.GatePhaseGo:
		return f.GoSince
	case model.GatePhaseHeld:
		return f.HeldSince
	case model.GatePhaseTurn:
		return f.TurnSince
	}
	return f.ReadSince
}

// sentence says what phase p of f waits for, and on whom.
func sentence(f Facts, p model.GatePhase) (string, string) {
	r := f.Reading
	head := short(r.Head)
	base := r.BaseBranch
	if base == "" {
		base = "main"
	}
	switch p {
	case model.GatePhaseUndriven:
		return "Nothing drives this task: " + f.Undriven + ".", WaitsOnOwner
	case model.GatePhaseGo:
		if f.Question != "" {
			return "Waits for your answer: " + f.Question, WaitsOnOwner
		}
		return "Green on " + head + "; it merges on your go.", WaitsOnOwner
	case model.GatePhaseUnreadable:
		return unreadable(f), WaitsOnForge
	case model.GatePhaseFixing:
		return fixing(r, head, base), WaitsOnWorker
	case model.GatePhaseCatchUp:
		if r.Behind > 0 {
			return fmt.Sprintf("%s is %d %s behind %s; fanin merges %s into the branch.", head, r.Behind,
				plural(r.Behind, "commit"), base, base), WaitsOnFanin
		}
		return fmt.Sprintf("%s is behind %s; fanin merges %s into the branch.", head, base, base), WaitsOnFanin
	case model.GatePhaseCI:
		return ciRuns(r, head), WaitsOnCI
	case model.GatePhaseReview:
		if r.Review == model.GateReviewNone {
			if len(r.FullMissing) > 0 {
				return fmt.Sprintf("The quick checks are green on %s%s; the review starts next.", head, counts(r)), WaitsOnReview
			}
			return fmt.Sprintf("CI is green on %s%s; the review starts next.", head, counts(r)), WaitsOnReview
		}
		if len(r.FullMissing) > 0 {
			return fmt.Sprintf("Review runs on %s; the quick checks are green%s.", head, counts(r)), WaitsOnReview
		}
		return fmt.Sprintf("Review runs on %s; CI is green%s.", head, counts(r)), WaitsOnReview
	case model.GatePhaseHeld:
		return greenWord(r) + " on " + head + ", but a hold stops the merge: " + f.Held + ".", WaitsOnHold
	case model.GatePhaseTurn:
		return fmt.Sprintf("%s on %s; place %d in the merge line, %s merges first.", greenWord(r), head, f.Position, f.Ahead),
			WaitsOnTurn
	}
	if f.Turn == model.GateTurnMerging {
		return fmt.Sprintf("fanin merges #%d at %s.", f.PR, head), WaitsOnFanin
	}
	return "Green on " + head + "; fanin merges it next.", WaitsOnFanin
}

// greenWord is how green a head past its quick checks and review is.
func greenWord(r model.GateReading) string {
	if len(r.FullMissing) > 0 {
		return "Quick green"
	}
	return "Green"
}

func unreadable(f Facts) string {
	r := f.Reading
	switch {
	case !f.Read:
		return fmt.Sprintf("The gate of #%d has not been read yet.", f.PR)
	case r.Unreadable:
		return fmt.Sprintf("The gate of #%d could not be read: %s.", f.PR, strings.TrimSuffix(r.Error, "."))
	case r.Review == model.GateReviewUnknown:
		return fmt.Sprintf("The review state of %s on #%d is unreadable.", short(r.Head), f.PR)
	}
	return fmt.Sprintf("The CI state of %s on #%d is unreadable.", short(r.Head), f.PR)
}

func fixing(r model.GateReading, head, base string) string {
	switch {
	case r.CI == model.GateCIRed:
		return fmt.Sprintf("CI is red on %s: %s failed. The worker fixes it.", head, names(r.Failed))
	case r.Base == model.GateBaseConflict:
		return fmt.Sprintf("%s conflicts with %s. The worker resolves it.", head, base)
	}
	return fmt.Sprintf("The review of %s is not ready. The worker fixes the findings.", head)
}

// BacklogClock is the clock format of a runner backlog's start in the CI sentence.
const BacklogClock = "15:04 UTC"

func ciRuns(r model.GateReading, head string) string {
	if len(r.FullMissing) > 0 && r.CI != model.GateCIRunning {
		quick := greenWord(r) + " on "
		if r.CI == model.GateCINone {
			quick = "No quick check has run on "
		}
		return quick + head + "; " + names(r.FullMissing) + " must still pass before it merges."
	}
	if r.Backlog() && !r.QueuedSince.IsZero() {
		return fmt.Sprintf("CI on %s waits for runners since %s: %s queued, %d of %d green.", head,
			r.QueuedSince.UTC().Format(BacklogClock), names(r.Open), r.Green, r.Total)
	}
	if r.Total == len(r.Open) && r.Green == 0 {
		return fmt.Sprintf("CI runs on %s: %s %s.", head, names(r.Open), plural2(len(r.Open), "is", "are")+
			" not done yet")
	}
	return fmt.Sprintf("CI runs on %s: %d of %d green, %s still running.", head, r.Green, r.Total, names(r.Open))
}

// eta is when CI on the reading's head is usually green, and the sentence that says so; both empty without history.
func eta(f Facts) (time.Time, string) {
	if f.Usual <= 0 || f.Reading.CIStarted.IsZero() || f.Now.IsZero() {
		return time.Time{}, ""
	}
	usual := fmt.Sprintf(" Usually green after %d min", Minutes(f.Usual))
	at := f.Reading.CIStarted.Add(f.Usual)
	left := at.Sub(f.Now)
	if left <= 0 {
		return time.Time{}, usual + "; this run takes longer."
	}
	return at, fmt.Sprintf("%s, about %d min left.", usual, Minutes(left))
}

// Minutes is d in whole minutes, rounded up, at least 1.
func Minutes(d time.Duration) int {
	return max(1, int((d+time.Minute-1)/time.Minute))
}

func counts(r model.GateReading) string {
	if r.Total == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d of %d)", r.Green, r.Total)
}

// names joins up to namesShown names as "a, b and c", counting the rest.
func names(ns []string) string {
	if len(ns) == 0 {
		return "a check"
	}
	shown := ns[:min(len(ns), namesShown)]
	if rest := len(ns) - len(shown); rest > 0 {
		return strings.Join(shown, ", ") + fmt.Sprintf(" and %d more", rest)
	}
	if len(shown) == 1 {
		return shown[0]
	}
	return strings.Join(shown[:len(shown)-1], ", ") + " and " + shown[len(shown)-1]
}

func short(head string) string {
	if head == "" {
		return "the head"
	}
	return head[:min(len(head), shortHead)]
}

func plural(n int, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}

func plural2(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
