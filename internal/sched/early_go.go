package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// earlyGo is why a go given before the ready verdict of its head ends once that head has an owner finding.
const earlyGo goEnd = "it was given before the head was ready for the go, so it covers no owner finding"

// lapsedGo is why a go given before the ready verdict of its head ends once the gate gave another verdict after it.
const lapsedGo goEnd = "it was given before the head was ready for the go, and the gate gave a verdict since"

// goCovers says whether the newest go of task id covers the owner findings of its head: it was given on a verdict ready
// for the go on that head (SCENARIOS MG-51).
func (s *GateControl) goCovers(ctx context.Context, id model.TaskID) (bool, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read what the go of %s covers: %w", id, err)
	}
	return f.GoCovers, nil
}

// uncarriedGo is why a go given before the ready verdict of its head ends once the PR has another head.
const uncarriedGo goEnd = "it was given before the head was ready for the go, so it is not carried to another head"

// goShort is why the newest go of task id, given for head from, does not reach the green answer res: it came before the
// ready verdict of from, and res has an owner finding or another head, or a verdict followed the go; "" when it does
// (SCENARIOS MG-52).
func (s *GateControl) goShort(ctx context.Context, id model.TaskID, from string, res gate.Result) (goEnd, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return "", fmt.Errorf("sched: read whether the go of %s still holds: %w", id, err)
	}
	switch {
	case f.GoCovers:
		return "", nil
	case len(ownerFindings(res)) != 0:
		return earlyGo, nil
	case f.GoSeq <= f.VerdictSeq:
		return lapsedGo, nil
	case from != res.Head:
		return uncarriedGo, nil
	}
	return "", nil
}

// unmergedEarlyGo is why a go given before the ready verdict of its head ends once its merge ended without merging.
const unmergedEarlyGo goEnd = "it was given before the head was ready for the go, and its merge ended without merging"

// standGo keeps the go of merge j for the next final gate answer, which merges on it or judges it (settleGo); a go
// given before the ready verdict of its head ends here because of why (SCENARIOS MG-53, MG-54).
func (s *Scheduler) standGo(ctx context.Context, j mergeJob, why goEnd) error {
	id := j.run.TaskID
	if s.goHead[id] == "" {
		return nil
	}
	covers, err := s.goCovers(ctx, id)
	if err != nil {
		return err
	}
	if !covers {
		return s.endGo(ctx, j.p, j.run, "", why)
	}
	s.goAgain[id] = true
	return nil
}

// endEarlyGo ends the standing go of run's task for the head of res when it was given too early to reach res.
func (s *GateControl) endEarlyGo(ctx context.Context, p config.Project, run model.Run, res gate.Result) error {
	if !s.host.standingGo(run.TaskID, res.Head) {
		return nil
	}
	why, err := s.goShort(ctx, run.TaskID, res.Head, res)
	if err != nil || why == "" {
		return err
	}
	return s.host.endGo(ctx, p, run, res.Head, why)
}
