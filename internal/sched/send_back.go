package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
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

// ownerSentBack applies owner_sent_back ev: a gating PR task's worker goes back to work with the owner's finding; a
// task that left gating meanwhile is left alone, its next gate turn on that head finds the event (gatedSentBack).
func (s *GateControl) ownerSentBack(ctx context.Context, p config.Project, ev model.Event) error {
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s sent back by the owner: %w", ev.TaskID, err)
	}
	runs, err := s.d.Store.Runs(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s sent back by the owner: %w", ev.TaskID, err)
	}
	if task.State != model.TaskGating || task.Shape != model.ShapePR || len(runs) == 0 {
		s.logFor(p.Name, task.ID, "").InfoContext(ctx, "sched: owner send back left alone: the task waits for no go",
			"state", task.State, "head", ev.Attrs[model.AttrHead])
		return nil
	}
	return s.sendBack(ctx, p, runs[len(runs)-1], task.PR, ev.Attrs[model.AttrHead], ev.Detail, "")
}

// sendBack ends any go for head, closes the gated question and nudges run with the owner's text as a review
// finding, and red, the red verdict of head, when set; a cold or gone worker is handed over to a fresh run with it.
// It counts no review nudge.
func (s *GateControl) sendBack(ctx context.Context, p config.Project, run model.Run, pr int,
	head, text, red string) error {
	if waits, err := s.host.awaitSlot(ctx, p, run); waits || err != nil {
		return err
	}
	if err := s.host.endGo(ctx, p, run, head, sentBackGo); err != nil {
		return err
	}
	if err := s.closeGated(ctx, run.TaskID); err != nil {
		return err
	}
	delete(s.covers, run.TaskID)
	delete(s.reviewed, run.TaskID)
	hint := fmt.Sprintf("#%d at %s: %s%s", pr, head, OwnerFindingLead, text)
	if red != "" {
		hint += SentBackRedLead + red
	}
	return s.nudgeRed(ctx, p, run, prompt.NudgeReview, prompt.Vars{Hint: hint}, nil, nil, withHead(head))
}

// workerRed are the red causes whose fix is the worker's, as redPR sends them back; any other red (a closed PR, an
// outage, an unposted check) takes its own path and leaves a deferred send back for a later gate turn.
var workerRed = map[gate.Cause]bool{gate.CauseConflict: true, gate.CauseCI: true, gate.CauseVerify: true,
	gate.CauseSeries: true, gate.CauseReserve: true, gate.CauseBehind: true, gate.CauseLearned: true,
	gate.CauseTimingFix: true, gate.CauseReview: true, gate.CauseNoReview: true}

// gatedSentBack handles a final gate answer res on a head that the owner sent back: it never merges nor asks for the
// go. A worker not yet sent to work since is sent back with the owner's finding, and with a worker red its verdict too;
// one that reported the head again goes to the owner when res is green, and takes the normal red path when it is red.
// A red of unknown head counts as the sent-back head. handled is false for any other head.
func (s *GateControl) gatedSentBack(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (handled bool, err error) {
	red := res.Verdict == gate.Red && res.Cause != gate.CauseOwner
	if red && !workerRed[res.Cause] {
		return false, nil
	}
	back, ok, err := s.sentBackEvent(ctx, run.TaskID, res.Head, red)
	if err != nil || !ok {
		return false, err
	}
	worked, err := s.workedSince(ctx, run.TaskID, back.Seq)
	if err != nil {
		return true, err
	}
	head := back.Attrs[model.AttrHead]
	switch {
	case !worked && red:
		return true, s.sendBack(ctx, p, run, pr, head, back.Detail, res.String())
	case !worked:
		return true, s.sendBack(ctx, p, run, pr, head, back.Detail, "")
	case red:
		return false, nil
	}
	return true, s.host.blockAnalysis(ctx, p, run, model.StopOther, fmt.Sprintf(SentBackUnmovedDetail, pr, head))
}

// sentBackEvent is the newest owner_sent_back of task id; ok is false when there is none for head. With anyHead an
// empty head matches it too.
func (s *GateControl) sentBackEvent(ctx context.Context, id model.TaskID, head string,
	anyHead bool) (model.Event, bool, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventOwnerSentBack)
	if err != nil {
		return model.Event{}, false, fmt.Errorf("sched: read the owner send backs of %s: %w", id, err)
	}
	if len(evs) == 0 {
		return model.Event{}, false, nil
	}
	back := evs[len(evs)-1]
	if (head != "" && back.Attrs[model.AttrHead] == head) || (head == "" && anyHead) {
		return back, true, nil
	}
	return model.Event{}, false, nil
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
