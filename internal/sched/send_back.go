package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// The words of a PR the owner sent back from its gated question (SCENARIOS MG-51, MG-52).
const (
	// OwnerFindingLead leads the owner's text in the review nudge of a PR the owner sent back.
	OwnerFindingLead = "the owner's second look sent it back with this finding: "
	// SentBackUnmovedDetail names PR %d and the head %s the owner sent back, which the worker reported again.
	SentBackUnmovedDetail = "#%d is still at %s, the head the owner sent back; it never merges"
	// SentBackRedLead leads the red verdict a deferred send back found on the head, after the owner's finding.
	SentBackRedLead = "; the gate of that head is red too: "
	// sentBackGo is why a go for the head the owner sent back ends.
	sentBackGo goEnd = "the owner sent the PR back"
)

// ownerSentBack applies owner_sent_back ev: a gating PR task's worker goes back to work with the owner's finding. A
// task the send back already put to work without the finding recorded gets it again; any other task is left alone
// and its next gate turn delivers it (gatedSentBack).
func (s *GateControl) ownerSentBack(ctx context.Context, p config.Project, ev model.Event) error {
	return s.applySentBack(ctx, p, ev, false)
}

// applySentBack is ownerSentBack; resumed delivers to any working run of a running task, as after a restart.
func (s *GateControl) applySentBack(ctx context.Context, p config.Project, ev model.Event, resumed bool) error {
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s sent back by the owner: %w", ev.TaskID, err)
	}
	runs, err := s.d.Store.Runs(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s sent back by the owner: %w", ev.TaskID, err)
	}
	done, err := s.delivered(ctx, ev)
	if err != nil || done || task.Shape != model.ShapePR || len(runs) == 0 {
		return err
	}
	last := runs[len(runs)-1]
	again := false
	if task.State == model.TaskRunning && last.State == model.RunWorking {
		again = resumed
		if !again {
			again, err = s.workedSince(ctx, task.ID, ev.Seq)
		}
		if err != nil {
			return err
		}
	}
	if task.State != model.TaskGating && !again {
		s.logFor(p.Name, task.ID, "").InfoContext(ctx, "sched: owner send back waits for the next gate turn",
			"state", task.State, "head", ev.Attrs[model.AttrHead])
		return nil
	}
	return s.sendBack(ctx, p, last, task.PR, ev, "")
}

// resumeSentBacks applies again, after a restart, each open task's newest send back whose finding never reached the
// worker, as a quota or host wait held it in memory only; a failed one waits for the next gate turn (SCENARIOS MG-52).
func (s *GateControl) resumeSentBacks(ctx context.Context) error {
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the open tasks for their send backs: %w", err)
	}
	for _, t := range tasks {
		p, ok := s.host.project(t.Project)
		if !ok || t.Shape != model.ShapePR {
			continue
		}
		evs, err := s.d.Store.TaskEventsOfType(ctx, t.ID, model.EventOwnerSentBack)
		if err != nil {
			return sentBackErr(t.ID, err)
		}
		if len(evs) == 0 {
			continue
		}
		if err := s.applySentBack(ctx, p, evs[len(evs)-1], true); err != nil {
			s.logFor(p.Name, t.ID, "").ErrorContext(ctx, "sched: resume the send back; the next gate turn delivers it",
				"err", err)
		}
	}
	return nil
}

// sendBack ends any go, closes the gated question and nudges run with the finding of send back ev as a review
// finding, and red, a red verdict, when set; a cold or gone worker is handed over to a fresh run with it. It counts no
// review nudge, and it records the delivery with the nudge once it is sent, so a held or failed one is repeated.
func (s *GateControl) sendBack(ctx context.Context, p config.Project, run model.Run, pr int, ev model.Event,
	red string) error {
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	head := ev.Attrs[model.AttrHead]
	if err := s.host.endGo(ctx, p, run, head, sentBackGo); err != nil {
		return err
	}
	if err := s.closeGated(ctx, run.TaskID); err != nil {
		return err
	}
	delete(s.covers, run.TaskID)
	delete(s.reviewed, run.TaskID)
	hint := fmt.Sprintf("#%d at %s: %s%s", pr, head, OwnerFindingLead, ev.Detail)
	if red != "" {
		hint += SentBackRedLead + red
	}
	return s.nudgeRed(ctx, p, run, prompt.NudgeReview, prompt.Vars{Hint: hint}, nil, nil, withHead(head),
		withRecord(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSentBackDelivered, Project: p.Name,
				TaskID: run.TaskID, RunID: run.ID, Attrs: model.Attrs{model.AttrHead: head}})
			return err
		}))
}

// delivered reports whether the finding of send back ev reached the worker.
func (s *GateControl) delivered(ctx context.Context, ev model.Event) (bool, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, ev.TaskID, model.EventSentBackDelivered)
	if err != nil {
		return false, fmt.Errorf("sched: read the send back deliveries of %s: %w", ev.TaskID, err)
	}
	for _, d := range evs {
		if d.Seq > ev.Seq {
			return true, nil
		}
	}
	return false, nil
}

// workerRed are the red causes whose fix is the worker's, as redPR sends them back; any other red (a closed PR, an
// outage, an unposted check) takes its own path and leaves a deferred send back for a later gate turn.
var workerRed = map[gate.Cause]bool{gate.CauseConflict: true, gate.CauseCI: true, gate.CauseVerify: true,
	gate.CauseSeries: true, gate.CauseReserve: true, gate.CauseBehind: true, gate.CauseLearned: true,
	gate.CauseTimingFix: true, gate.CauseReview: true, gate.CauseNoReview: true}

// gatedSentBack handles a final gate answer res of a task the owner sent back: it never merges nor asks for the go.
// An undelivered send back goes to the worker on any head, with a worker red's verdict too. Once it was delivered,
// a head the owner ever sent back goes to the owner when res is green and takes the normal red path when it is red.
// Any other red (a closed PR, an outage) takes its own path. handled is false for any other answer.
func (s *GateControl) gatedSentBack(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (handled bool, err error) {
	red := res.Verdict == gate.Red && res.Cause != gate.CauseOwner
	if red && !workerRed[res.Cause] {
		return false, nil
	}
	evs, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventOwnerSentBack)
	if err != nil || len(evs) == 0 {
		return false, sentBackErr(run.TaskID, err)
	}
	newest := evs[len(evs)-1]
	done, err := s.delivered(ctx, newest)
	if err != nil {
		return true, err
	}
	if !done {
		line := ""
		if red {
			line = res.String()
		}
		return true, s.sendBack(ctx, p, run, pr, newest, line)
	}
	if red || !sentBackHead(evs, res.Head) {
		return false, nil
	}
	return true, s.host.blockAnalysis(ctx, p, run, model.StopOther, fmt.Sprintf(SentBackUnmovedDetail, pr, res.Head))
}

// sentBackErr wraps a failed read of task id's send backs; nil stays nil.
func sentBackErr(id model.TaskID, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("sched: read the owner send backs of %s: %w", id, err)
}

// sentBackHead reports whether head is one of the heads of send backs evs.
func sentBackHead(evs []model.Event, head string) bool {
	for _, ev := range evs {
		if head != "" && ev.Attrs[model.AttrHead] == head {
			return true
		}
	}
	return false
}

// sentBackStop refuses the forge merge of head when the owner ever sent that head back; otherwise it records the call
// in the same transaction, so a send back after it is refused (SCENARIOS MG-52).
func (s *MergeQueue) sentBackStop(ctx context.Context, j mergeJob, head string) (mergeEnd, bool) {
	back := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		evs, err := tx.TaskEventsOfType(ctx, j.run.TaskID, model.EventOwnerSentBack)
		if err != nil {
			return err
		}
		if back = sentBackHead(evs, head); back {
			return nil
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventMergeCalled, Project: j.p.Name, TaskID: j.run.TaskID,
			RunID: j.run.ID, Attrs: model.Attrs{model.AttrHead: head}})
		return err
	})
	if err != nil {
		return mergeEnd{err: fmt.Errorf("sched: check the send backs of %s before its merge: %w", j.run.TaskID, err)}, true
	}
	if back {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, "sched: merge dropped: the owner sent that head back",
			"pr", j.ref(), "head", head)
		return mergeEnd{outdated: true}, true
	}
	return mergeEnd{}, false
}

// mergeCallEnded records a forge merge call of head that ended with err and merged nothing, so the owner may send that
// head back again (SCENARIOS MG-52); a failed record leaves the send back refused.
func (s *MergeQueue) mergeCallEnded(ctx context.Context, j mergeJob, head string, err error) {
	if err == nil {
		return
	}
	rerr := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeCallFailed, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Attrs: model.Attrs{model.AttrHead: head}})
		return err
	})
	if rerr != nil {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).WarnContext(ctx, "sched: record the failed merge call",
			"pr", j.ref(), "head", head, "err", rerr)
	}
}

// workedSince reports whether a run of task id was put to work after event seq.
func (s *GateControl) workedSince(ctx context.Context, id model.TaskID, seq int64) (bool, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventRunState)
	if err != nil {
		return false, fmt.Errorf("sched: read the run states of %s: %w", id, err)
	}
	for _, ev := range evs {
		if ev.Seq > seq && ev.Attrs[model.AttrRunState] == string(model.RunWorking) {
			return true, nil
		}
	}
	return false, nil
}
