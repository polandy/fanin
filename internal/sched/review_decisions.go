package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ReviewDecisionsHeld is logged when a review start waits because the worker is sent back for missing decisions.
const ReviewDecisionsHeld = "sched: fanin review waits, the PR description misses decisions"

// decisionsHold reads the decisions the PR description misses before the review of head starts and reports whether
// the start waits: for the read, or for a worker sent back once for this head. A read that fails, a worker that is
// gone or a spent nudge budget lets the review run (SCENARIOS AW-74).
func (s *GateControl) decisionsHold(ctx context.Context, p config.Project, run model.Run, pr int,
	head string) (bool, error) {
	if s.d.Decisions == nil || head == "" || s.decided[run.TaskID] == head {
		return false, nil
	}
	if s.deciding[run.TaskID].head == head {
		return true, nil
	}
	start, err := s.decisionState(ctx, run)
	if err != nil {
		return false, err
	}
	s.decideSeq++
	seq := s.decideSeq
	s.deciding[run.TaskID] = decidingRead{head: head, seq: seq}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		read, err := s.d.Decisions.Missing(ctx, run, pr)
		s.host.post(ctx, func(ctx context.Context) {
			if err := s.decisionsAnswered(ctx, p, run, pr, head, seq, start, read, err); err != nil {
				s.host.fail(ctx, err)
			}
		})
	})
	return true, nil
}

// decidingRead is the description read of one head a task waits for; seq tells it from a later read of the same head.
type decidingRead struct {
	head string
	seq  uint64
}

// decisionsAnswered applies read number seq of head to the task it started for; an answer a newer read took over,
// of an ended task or of a task that left the states it started in is dropped, and the gate decides again. An answer
// that names another head settles this one unread, so the review runs as it did before the read.
func (s *GateControl) decisionsAnswered(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	seq uint64, start decidedState, read model.DescriptionRead, readErr error) error {
	if s.deciding[run.TaskID].seq != seq {
		return nil
	}
	delete(s.deciding, run.TaskID)
	if s.decisionEnded(ctx, run.TaskID) {
		return nil
	}
	now, err := s.decisionState(ctx, run)
	if err != nil || now != start {
		delete(s.fresh.hold, run.TaskID)
		return err
	}
	if read.Head != "" && read.Head != head {
		readErr = fmt.Errorf("sched: the PR description read names head %s, not %s", read.Head, head)
	}
	if err := s.decisionsRead(ctx, p, run, pr, head, read, readErr); err != nil {
		return err
	}
	return s.releaseFresh(ctx, p, run)
}

// releaseFresh ends the hold a read set for a fresh review that did not start (a quota or a rate hold began during
// the read): a rate hold keeps it until the hold ends, anything else frees the task for a worker, as holdFresh does.
func (s *GateControl) releaseFresh(ctx context.Context, p config.Project, run model.Run) error {
	if !s.fresh.hold[run.TaskID] {
		return nil
	}
	if leased, err := s.host.hasLease(ctx, run.TaskID, model.LeaseReview); err != nil || leased {
		return err
	}
	delete(s.fresh.hold, run.TaskID)
	held, err := s.host.rateHeld(ctx, p, run, gate.TimerRetry)
	if held {
		s.fresh.hold[run.TaskID], s.fresh.until[run.TaskID] = true, s.host.rateHoldEnd(p)
	}
	return err
}

// decisionsRead sends the worker back once for the missing decisions of head, else starts the review.
func (s *GateControl) decisionsRead(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	read model.DescriptionRead, readErr error) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if readErr != nil {
		s.decided[run.TaskID] = head
		log.WarnContext(ctx, "sched: PR description unread, the review starts", "pr", pr, "err", readErr)
		return s.review(ctx, p, run, pr, head)
	}
	if len(read.Missing) == 0 {
		s.decided[run.TaskID] = head
		return s.review(ctx, p, run, pr, head)
	}
	told, err := s.toldDecisions(ctx, run, head)
	if err != nil {
		return err
	}
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return err
	}
	if told || cur.State.Terminal() || cur.Worker.Pane == "" || cur.Budget.ReviewNudges >= ReviewNudges {
		s.decided[run.TaskID] = head
		return s.review(ctx, p, run, pr, head)
	}
	// A worker that waits for a slot is sent back when it has one: the head stays unsettled and is read again.
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	s.decided[run.TaskID] = head
	log.InfoContext(ctx, ReviewDecisionsHeld, "pr", pr, "head", head, "missing", len(read.Missing))
	return s.nudgeRed(ctx, p, cur, prompt.NudgeDecisions, prompt.Vars{Hint: faninmcp.MissingDecisionsText(read.Missing)},
		nil, func(b *model.Budget) { b.ReviewNudges++ }, withHead(head))
}

// toldDecisions reports whether the task got nudge-decisions on head already, from any of its runs.
func (s *GateControl) toldDecisions(ctx context.Context, run model.Run, head string) (bool, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventWorkerNudged)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.Detail == string(prompt.NudgeDecisions) && ev.Attrs[model.AttrHead] == head
	}), nil
}

// decidedState is the states of a task and its run when a description read starts.
type decidedState struct {
	task model.TaskState
	run  model.RunState
}

// decisionState reads the states a description read must find unchanged when it returns.
func (s *GateControl) decisionState(ctx context.Context, run model.Run) (decidedState, error) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return decidedState{}, err
	}
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return decidedState{}, err
	}
	return decidedState{task: task.State, run: cur.State}, nil
}

// decisionEnded reports whether the loop stops or the task has ended, so a read has nothing to apply to.
func (s *GateControl) decisionEnded(ctx context.Context, id model.TaskID) bool {
	return ctx.Err() != nil || s.host.gone(ctx, id)
}
