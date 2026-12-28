package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// ErrNoNudgeKind is a nudge template that has no kind for its worker_nudged event; add it to nudgeKinds.
var ErrNoNudgeKind = errors.New("sched: nudge without an event kind")

// nudgeKinds is the kind each shipped nudge carries in the attrs of its worker_nudged event (SCENARIOS EA-6).
var nudgeKinds = map[prompt.Name]model.NudgeKind{
	prompt.NudgeContinue:     model.NudgeKindContinue,
	prompt.NudgeSecure:       model.NudgeKindSecure,
	prompt.NudgeSecurePR:     model.NudgeKindSecure,
	prompt.NudgeSecured:      model.NudgeKindSecure,
	prompt.NudgeStall:        model.NudgeKindStall,
	prompt.NudgeRegate:       model.NudgeKindRegate,
	prompt.NudgeCIFixed:      model.NudgeKindCIFixed,
	prompt.NudgeCIGreen:      model.NudgeKindCIFixed,
	prompt.NudgeFix:          model.NudgeKindFix,
	prompt.NudgeReview:       model.NudgeKindReview,
	prompt.NudgeVerify:       model.NudgeKindVerify,
	prompt.NudgeConflict:     model.NudgeKindConflict,
	prompt.NudgePushed:       model.NudgeKindPushed,
	prompt.NudgeLate:         model.NudgeKindLate,
	prompt.NudgeVerifyRed:    model.NudgeKindVerifyRed,
	prompt.NudgeOwnRed:       model.NudgeKindVerifyRed,
	prompt.NudgeReserveGap:   model.NudgeKindVerifyRed,
	prompt.NudgeQuotaResumed: model.NudgeKindQuota,
	prompt.NudgeClash:        model.NudgeKindClash,
	prompt.NudgeScopeWidened: model.NudgeKindScope,
	prompt.NudgeScopeHint:    model.NudgeKindScope,
	prompt.NudgeHygiene:      model.NudgeKindHygiene,
	prompt.NudgeHeadMoved:    model.NudgeKindHeadMoved,
	prompt.NudgeNoPush:       model.NudgeKindNoPush,
	prompt.NudgeDecisions:    model.NudgeKindReview,
}

// nudgeKind is the kind of nudge name.
func nudgeKind(name prompt.Name) (model.NudgeKind, error) {
	kind, ok := nudgeKinds[name]
	if !ok {
		return "", fmt.Errorf("%w: %q; add it to nudgeKinds", ErrNoNudgeKind, name)
	}
	return kind, nil
}

// ErrNoGateReason is a red gate cause that has no reason for its gate_verdict event; add it to gateReason.
var ErrNoGateReason = errors.New("sched: gate cause without an event reason")

// gateReason is the reason attr of a red gate result with cause c (SCENARIOS EA-3).
func gateReason(c gate.Cause) (model.GateReason, error) {
	switch c {
	case gate.CauseCI:
		return model.ReasonCIRed, nil
	case gate.CauseConflict, gate.CauseSeries, gate.CauseReserve, gate.CauseClash:
		return model.ReasonConflict, nil
	case gate.CauseClosed:
		return model.ReasonClosed, nil
	case gate.CauseTimeout, gate.CauseUnposted, gate.CauseNeverStarted, gate.CauseOutage:
		return model.ReasonChecksPending, nil
	case gate.CauseBehind:
		return model.ReasonBehind, nil
	case gate.CauseReview, gate.CauseNoReview:
		return model.ReasonReviewNotReady, nil
	case gate.CauseOwner:
		return model.ReasonGuardedPath, nil
	case gate.CauseVerify, gate.CauseNoVerify:
		return model.ReasonVerifyFailed, nil
	case gate.CauseLearned:
		return model.ReasonLearned, nil
	case gate.CauseLearnModifiesCode:
		return model.ReasonLearnModifiesCode, nil
	case gate.CauseTimingFix:
		return model.ReasonTimingFix, nil
	}
	return "", fmt.Errorf("%w: %q; add it to gateReason", ErrNoGateReason, c)
}

// redVerdict records the red gate result res of v's PR as a gate_verdict with its reason and cause (SCENARIOS EA-3, RC-1).
func (s *Scheduler) redVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result) error {
	reason, err := gateReason(res.Cause)
	if err != nil {
		return err
	}
	v.State, v.Summary, v.At, v.Reason = model.VerdictRed, res.String(), s.d.Clock.Now(), reason
	v.BaseConflict = res.Cause == gate.CauseConflict
	detail, attrs, err := v.Record()
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	cause := model.ClassifyRed(reason, v.Red, v.Cause+"\n"+v.Summary)
	attrs[model.AttrRedCause] = string(cause)
	err = s.recordVerdict(ctx, p, run, v, detail, attrs)
	if err == nil {
		s.learnOnRed(ctx, p, cause)
	}
	return err
}
