package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// MergeBlockedLog is logged when a merge stops because its worker reported a standing block meanwhile.
const MergeBlockedLog = "sched: merge stopped, the worker reported a block"

// standingBlock is the newest of runs with a result when it reported blocked for a reason a green gate does not
// disprove: only a red check outside the diff is answered by green checks (SCENARIOS MG-41).
func standingBlock(runs []model.Run) (model.Run, bool) {
	for _, run := range slices.Backward(runs) {
		if run.Result == nil {
			continue
		}
		return run, run.Result.Kind == model.ResultBlocked && run.Result.Reason != model.ReasonVerifyRedOutsideDiff
	}
	return model.Run{}, false
}

// openBlock is the standingBlock of runs that the owner has not answered yet.
func openBlock(ctx context.Context, st *store.Store, runs []model.Run) (model.Run, bool, error) {
	run, ok := standingBlock(runs)
	if !ok {
		return model.Run{}, false, nil
	}
	answered, err := blockAnswered(ctx, st, run)
	if err != nil {
		return model.Run{}, false, fmt.Errorf("sched: read the owner's answer to the block of %s: %w", run.ID, err)
	}
	return run, !answered, nil
}

// blockAnswered reports whether the owner resumed the task or retried its gate as the move right after the question
// about the block of run. Any other move in between, or an answer fanind gave itself, is none.
func blockAnswered(ctx context.Context, st *store.Store, run model.Run) (bool, error) {
	facts, err := st.RunDecisionFacts(ctx, run.ID)
	if err != nil {
		return false, err
	}
	evs, err := st.TaskEventsOfType(ctx, run.TaskID, model.EventTaskState)
	if err != nil {
		return false, err
	}
	asked := false
	for _, ev := range evs {
		switch {
		case ev.Seq <= facts.ResultSeq:
		case asksBlock(run, ev.Detail):
			asked = true
		case asked && ownerAnswer(ev.Detail):
			return true, nil
		default:
			asked = false
		}
	}
	return false, nil
}

// ownerAnswer reports whether the task_state detail is a resume or gate retry the owner gave, not fanind's auto answer.
func ownerAnswer(detail string) bool {
	for _, lead := range []string{owner.ResumeDetail, owner.RetryGateDetail} {
		if reason, ok := strings.CutPrefix(detail, lead); ok {
			return !strings.HasPrefix(reason, ": "+owner.AutoAnswerReason)
		}
	}
	return false
}

// asksBlock reports whether the task_state detail asks the owner about the block of run: one of blockQuestions, or the
// own red question, whose text also names the red checks (SCENARIOS BR-18).
func asksBlock(run model.Run, detail string) bool {
	return slices.Contains(blockQuestions(run), detail) ||
		strings.HasPrefix(detail, BlockedDetail+run.Worker.Agent+": "+OwnRedDetail)
}

// blockQuestions are the stored details of the moves that ask the owner about the block of run: the plain question
// and the two pauses of an env_broken report.
func blockQuestions(run model.Run) []string {
	paused, text := PausedDetail+run.Worker.Agent+": ", run.Result.Text
	return []string{model.CapField(blockedDetail(run)), model.CapField(paused + string(model.ReasonEnvBroken) + ": " + text),
		model.CapField(paused + RepeatedEnvDetail + text)}
}

// blockedDetail is the detail of the question about the block of run, with the worker's text.
func blockedDetail(run model.Run) string {
	return BlockedDetail + run.Worker.Agent + ": " + run.Result.Text
}

// askBlocked ends the gate of the task of blocked run and asks the owner with the worker's text.
func (s *GateControl) askBlocked(ctx context.Context, p config.Project, run model.Run) error {
	delete(s.host.gateStates(), run.TaskID)
	delete(s.host.heldMerges(), run.TaskID)
	return s.host.askOwner(ctx, p, run, blockedCause(run.Result.Reason), blockedDetail(run))
}

// blockedInGate asks the owner about a standing block of gating task; asked is false when there is none.
func (s *GateControl) blockedInGate(ctx context.Context, p config.Project, id model.TaskID) (asked bool, err error) {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	run, ok, err := openBlock(ctx, s.d.Store, runs)
	if err != nil || !ok {
		return false, err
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
	_, blocked, err := openBlock(ctx, s.d.Store, runs)
	return blocked, err
}
