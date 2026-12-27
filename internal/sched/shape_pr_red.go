package sched

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// redWhy is the reason text of a red gate and the detail of a task it pauses.
type redWhy struct {
	why, paused string
}

// reviewRed sends the worker back with a review nudge while its budget lasts: a changed description is reviewed
// again, an accepted or arbitrated red waits, a nudge on the same head and hint is not sent twice.
func (s *GateControl) reviewRed(ctx context.Context, p config.Project, run, cur model.Run, pr int, res gate.Result,
	w redWhy) error {
	why, paused := w.why, w.paused
	if res.Cause == gate.CauseReview && s.descriptionChanged(ctx, p, run, pr) {
		delete(s.reviewed, run.TaskID)
		return s.review(ctx, p, run, pr, res.Head)
	}
	if done, err := s.acceptedOrArbiter(ctx, p, run, pr, res); done || err != nil {
		return err
	}
	if done, err := s.host.freshReviewTurn(ctx, p, cur, pr, res.Head, paused); done || err != nil {
		return err
	}
	if cur.Budget.ReviewNudges >= ReviewNudges {
		return s.nudgesSpent(ctx, p, run, pr, paused, cur.Budget.ReviewNudges)
	}
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	hint := s.host.reviewHint(ctx, p, run, pr, res.Head, why) + s.descriptionSuffix(ctx, p, run, pr)
	key := reviewKey(res.Head, hint)
	if s.nudgedReview[run.ID].key == key {
		return s.repoll(ctx, p, run, pr, res.Head, paused+"; review nudged on this head")
	}
	s.nudgedReview[run.ID] = reviewNudged{key: key}
	return s.nudgeRed(ctx, p, cur, prompt.NudgeReview, prompt.Vars{Hint: hint}, nil,
		func(b *model.Budget) { b.ReviewNudges++ }, s.host.stopsCI(p, run, pr, res))
}

// fixRed sends the worker back with a fix, conflict or verify nudge unless a hold parks it, a spent conflict
// ladder finds the conflict stale, triage handles it or its fix rounds are spent.
func (s *GateControl) fixRed(ctx context.Context, p config.Project, run, cur model.Run, pr int, res gate.Result,
	w redWhy) error {
	why := w.why
	if parked, err := s.parkedRed(ctx, p, cur, pr, res); parked || err != nil {
		return err
	}
	name := prompt.NudgeFix
	if res.Cause == gate.CauseConflict {
		if done, err := s.conflictSpent(ctx, p, run, pr, w.paused); done || err != nil {
			return err
		}
		name = prompt.NudgeConflict
	}
	if res.Cause == gate.CauseVerify {
		name = prompt.NudgeVerify
		why = s.host.verifyHint(p, run.TaskID, res, why)
	}
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	handled, note, err := s.host.triageRed(ctx, p, cur, pr, res, why)
	if handled || err != nil {
		return err
	}
	why += note
	if handled, err := s.host.breakOrDiagnose(ctx, p, cur, pr, res, why); handled || err != nil {
		return err
	}
	if handled, err := s.fixRoundsSpent(ctx, p, cur); handled || err != nil {
		return err
	}
	var logTail logReader
	if (name == prompt.NudgeFix || slices.Contains(res.Also, gate.CauseCI)) && s.d.FailLog != nil {
		logTail = func(ctx context.Context) failText { return s.host.failLog(ctx, p, run, pr) }
	}
	v := prompt.Vars{Hint: why, Review: s.host.alsoReview(ctx, p, run, pr, res)}
	if name == prompt.NudgeFix {
		v.RedCauses = s.host.redCauses(ctx, p)
		v.Memory = s.host.memory(ctx, p)
	}
	opts, err := s.fixOpts(ctx, p, run, cur, pr, res)
	if err != nil {
		return err
	}
	return s.nudgeRed(ctx, p, cur, name, v, logTail, func(b *model.Budget) { b.FixRounds++ }, opts...)
}

// fixOpts are the options of a fix round's nudge; one that carries a not-ready review too stops the CI (GH-118).
func (s *GateControl) fixOpts(ctx context.Context, p config.Project, run, cur model.Run, pr int,
	res gate.Result) ([]nudgeOpt, error) {
	opts, err := s.host.effortOpts(ctx, p, cur)
	if err != nil || !slices.Contains(res.Also, gate.CauseReview) {
		return opts, err
	}
	return append(opts, s.host.stopsCI(p, run, pr, res)), nil
}

// parkedRed parks a CI or verify red on a reserved number wait, records a shared red and parks the run on a hold;
// parked is true when the run waits instead of a nudge.
func (s *GateControl) parkedRed(ctx context.Context, p config.Project, cur model.Run, pr int, res gate.Result) (bool,
	error) {
	if res.Cause == gate.CauseCI || res.Cause == gate.CauseVerify {
		if parked, err := s.host.parkRedOnReserve(ctx, p, cur); parked || err != nil {
			return true, err
		}
	}
	if err := s.host.sharedRed(ctx, p, cur, pr, res); err != nil {
		return true, err
	}
	return s.host.parkOnHold(ctx, p, cur, pr, res)
}

// conflictSpent handles a conflict red whose ConflictNudges are spent: a conflict the forge no longer confirms
// re-polls, an unreadable check asks the owner; done is false while the ladder lasts or the conflict stands.
func (s *GateControl) conflictSpent(ctx context.Context, p config.Project, run model.Run, pr int,
	paused string) (bool, error) {
	n, err := s.nudgesOf(ctx, run.TaskID, prompt.NudgeConflict)
	if err != nil {
		return true, err
	}
	if n < ConflictNudges {
		return false, nil
	}
	stale, err := s.staleConflict(ctx, p, run, pr)
	if err != nil {
		ref := "#" + strconv.Itoa(pr)
		return true, s.host.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	if stale {
		return true, s.repoll(ctx, p, run, pr, "", paused+"; conflict not confirmed")
	}
	return false, nil
}

// fixRoundsSpent counts the fix round of cur; when the round spends or raises a budget the run is handed over
// instead of nudged, and handled is true.
func (s *GateControl) fixRoundsSpent(ctx context.Context, p config.Project, cur model.Run) (bool, error) {
	b := cur.Budget
	b.FixRounds++
	reason, rollWhy := spentOrRaised(b, p.Budgets)
	if reason == "" {
		return false, nil
	}
	s.d.Stats.NudgeAvoided()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunCounts(ctx, cur.ID, b)
	})
	if err != nil {
		return true, fmt.Errorf("sched: count the fix round of %s: %w", cur.ID, err)
	}
	return true, s.host.handOver(ctx, p, cur, reason, rollWhy, model.TaskPaused)
}
