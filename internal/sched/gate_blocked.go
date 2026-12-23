package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// MergeBlockedLog is logged when a merge stops because its worker reported a standing block meanwhile.
const MergeBlockedLog = "sched: merge stopped, the worker reported a block"

// standingBlock is the newest of runs when it reported blocked for a reason a green gate does not disprove: only a
// red check outside the diff is answered by green checks (SCENARIOS MG-41).
func standingBlock(runs []model.Run) (model.Run, bool) {
	if len(runs) == 0 {
		return model.Run{}, false
	}
	last := runs[len(runs)-1]
	if last.Result == nil || last.Result.Kind != model.ResultBlocked ||
		last.Result.Reason == model.ReasonVerifyRedOutsideDiff {
		return model.Run{}, false
	}
	return last, true
}

// askBlocked ends the gate of the task of blocked run and asks the owner with the worker's text.
func (s *GateControl) askBlocked(ctx context.Context, p config.Project, run model.Run) error {
	delete(s.host.gateStates(), run.TaskID)
	delete(s.host.heldMerges(), run.TaskID)
	return s.host.askOwner(ctx, p, run, blockedCause(run.Result.Reason), BlockedDetail+run.Worker.Agent+": "+run.Result.Text)
}

// blockedInGate asks the owner about a standing block of gating task; asked is false when there is none.
func (s *GateControl) blockedInGate(ctx context.Context, p config.Project, id model.TaskID) (asked bool, err error) {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	run, ok := standingBlock(runs)
	if !ok {
		return false, nil
	}
	return true, s.askBlocked(ctx, p, run)
}

// turnInFlight reports whether a gate read, review, check or merge of task id is in flight, whose answer would still
// act on the task after a move to the owner.
func (s *GateControl) turnInFlight(ctx context.Context, id model.TaskID) (bool, error) {
	if s.host.busyTurns()[id] != turnIdle {
		return true, nil
	}
	for _, k := range []model.LeaseKind{model.LeaseMerge, model.LeasePreGo, model.LeaseVerify, model.LeaseReview} {
		if has, err := s.host.hasLease(ctx, id, k); err != nil || has {
			return has, err
		}
	}
	return false, nil
}

// blockedReported asks at once about a standing block reported while task id gates; with a turn in flight the green
// verdict or the end of the merge asks instead (SCENARIOS BR-3, MG-41).
func (s *GateControl) blockedReported(ctx context.Context, p config.Project, id model.TaskID) error {
	if busy, err := s.turnInFlight(ctx, id); busy || err != nil {
		return err
	}
	_, err := s.blockedInGate(ctx, p, id)
	return err
}

// mergeBlocked stops a merge right before its forge call when a standing block was reported since it started
// (SCENARIOS MG-41). It runs off the loop.
func (s *MergeQueue) mergeBlocked(ctx context.Context, j mergeJob) (mergeEnd, bool) {
	blocked, err := s.blockStands(ctx, j)
	if err != nil {
		return mergeEnd{err: err}, true
	}
	if blocked {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, MergeBlockedLog, "pr", j.ref())
	}
	return mergeEnd{blocked: blocked}, blocked
}

// blockStands reports whether the PR task of j has a standing block.
func (s *MergeQueue) blockStands(ctx context.Context, j mergeJob) (bool, error) {
	if j.shape != model.ShapePR {
		return false, nil
	}
	runs, err := s.d.Store.Runs(ctx, j.run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s for a block: %w", j.run.TaskID, err)
	}
	_, blocked := standingBlock(runs)
	return blocked, nil
}
