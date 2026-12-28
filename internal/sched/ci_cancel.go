package sched

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The log lines of the CI fanind stops on a head its review sent back (SCENARIOS GH-121, GH-123).
const (
	CIStopped        = "sched: review sent the head back, its CI runs are cancelled"
	CIStopSkipped    = "sched: CI runs of the sent back head not cancelled"
	CIAcceptUnstored = "sched: accepted cancel of CI runs not recorded, a run that ended cancelled turns the head red"
	CICancelFailed   = "sched: cancel of a CI run not confirmed, the gate reads the run again"
	CIRerunStarted   = "sched: the stop of the CI runs is answered"
	CIRerunFailed    = "sched: CI runs fanind cancelled not started again, the next gate read tries again"
	CIRerunNotEnded  = "sched: a CI run fanind cancelled has not ended, the next gate read tries again"
)

// CIRuns stops the workflow runs of a PR head and starts them again (SCENARIOS GH-121 to GH-123).
type CIRuns interface {
	// ActiveRuns returns the pull_request runs of head that have not ended; none when head is no longer the head of
	// PR pr or p's forge cannot cancel runs.
	ActiveRuns(ctx context.Context, p config.Project, pr int, head string) ([]forge.RunAttempt, error)
	// CancelRun cancels one run and reports whether the forge accepted it; a run that has ended is no error.
	CancelRun(ctx context.Context, p config.Project, id int64) (accepted bool, err error)
	// RerunCancelled reads every run of st again and reruns those that only an accepted cancel ended; done is false, and
	// nothing is rerun, while one of them has not ended.
	RerunCancelled(ctx context.Context, p config.Project, st gate.StoppedCI) (rerun CIRerun, done bool, err error)
}

// CIRerun is the runs started again after a cancel and when the last of their stopped attempts ended by the forge's
// clock: a check of the new attempt started after it. Lost are the runs that ended cancelled and are not started
// again; with one of them no run is (SCENARIOS GH-124).
type CIRerun struct {
	Runs  []int64
	Ended time.Time
	Lost  []int64
}

// stopsCI is the nudge option that stops the CI of the head res was read on once the worker has its review nudge.
func (s *Scheduler) stopsCI(p config.Project, run model.Run, pr int, res gate.Result) nudgeOpt {
	return withSent(func(ctx context.Context) { s.stopRejectedCI(ctx, p, run, pr, res.Head) })
}

// stopRejectedCI cancels the runs still going on the head the review sent back. It never fails the gate: what it
// cannot read or cancel is logged and runs on (SCENARIOS GH-121, GH-122).
func (s *Scheduler) stopRejectedCI(ctx context.Context, p config.Project, run model.Run, pr int, gated string) {
	if s.d.CIRuns == nil || !p.Gate.GitHub.CancelRejectedCI || s.arbiterRules(run.TaskID) {
		return
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	head, err := s.rejectedHead(ctx, p, run.TaskID, pr, gated)
	if err != nil {
		log.WarnContext(ctx, CIStopSkipped, "pr", pr, "err", err)
	}
	if err != nil || head == "" {
		return
	}
	s.goCounted(ctx, log, func(ctx context.Context) {
		active, err := s.d.CIRuns.ActiveRuns(ctx, p, pr, head)
		s.post(ctx, func(ctx context.Context) {
			if err == nil && len(active) > 0 && ctx.Err() == nil {
				err = s.cancelRuns(ctx, p, run, head, active)
			}
			if err != nil {
				log.WarnContext(ctx, CIStopSkipped, "pr", pr, "head", head, "err", err)
			}
		})
	})
}

// rejectedHead is the newest reviewed head of task id when that review is not ready, still needs a code change and
// its CI was not stopped before; else "". A gated head other than the reviewed one is none.
func (s *Scheduler) rejectedHead(ctx context.Context, p config.Project, id model.TaskID, pr int,
	gated string) (string, error) {
	evs, err := s.reviewEvents(ctx, id)
	if err != nil {
		return "", err
	}
	head := newestReviewed(evs)
	if head == "" || gated != "" && gated != head || !reviewsOf(evs, head).notReady() {
		return "", nil
	}
	ledger, _, err := s.d.Store.BlockerLedger(ctx, p.Name, pr)
	if err != nil {
		return "", fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, pr, err)
	}
	if !slices.ContainsFunc(ledger, needsCommit) {
		return "", nil
	}
	stopped, err := s.d.stoppedCI(ctx, id)
	if err != nil || stopped.Of(head).Head != "" {
		return "", err
	}
	return head, nil
}

// needsCommit reports whether b is open and only a new commit resolves it: a follow-up has its own task, a
// description blocker an edit of the PR text.
func needsCommit(b model.Blocker) bool {
	return b.Open() && b.Class != model.BlockerDescription && b.Class != model.BlockerFollowUp
}

// cancelRuns records the cancel of active, then cancels them off the loop, unless the task has left its worker or head
// was stopped since: a second stop would hide the runs of the first (SCENARIOS GH-122).
func (s *Scheduler) cancelRuns(ctx context.Context, p config.Project, run model.Run, head string,
	active []forge.RunAttempt) error {
	stopped, err := s.d.stoppedCI(ctx, run.TaskID)
	if err != nil || stopped.Of(head).Head != "" {
		return err
	}
	ids, attempts := splitRuns(active)
	stored := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil || task.State != model.TaskRunning && task.State != model.TaskQueued {
			return err
		}
		stored = true
		runs := model.JoinRunIDs(ids)
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelled, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, At: s.d.Clock.Now(), Detail: "runs " + runs + " on " + head,
			Attrs: model.Attrs{model.AttrHead: head, model.AttrRuns: runs, model.AttrAttempts: model.JoinRunIDs(attempts)}})
		return err
	})
	if err != nil || !stored {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, CIStopped, "head", head, "runs", ids)
	s.ciRerunning[run.TaskID] = true // the gate does not judge the runs before their cancels are answered
	s.goCounted(ctx, log, func(ctx context.Context) {
		var accepted []forge.RunAttempt
		for _, r := range active {
			ok, err := s.d.CIRuns.CancelRun(ctx, p, r.ID)
			if err != nil {
				log.WarnContext(ctx, CICancelFailed, "head", head, "ci_run", r.ID, "err", err)
			}
			if ok {
				accepted = append(accepted, r)
			}
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.ciRerunning, run.TaskID)
			if len(accepted) > 0 {
				s.recordAccepted(ctx, p, run, head, accepted)
			}
		})
	})
	return nil
}

// recordAccepted stores the runs whose cancel the forge accepted: only their cancelled checks does the gate hold, and
// only they are run again (SCENARIOS GH-124).
func (s *Scheduler) recordAccepted(ctx context.Context, p config.Project, run model.Run, head string,
	accepted []forge.RunAttempt) {
	ids, attempts := splitRuns(accepted)
	runs := model.JoinRunIDs(ids)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelAccepted, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, At: s.d.Clock.Now(), Detail: "cancel of runs " + runs + " on " + head + " accepted",
			Attrs: model.Attrs{model.AttrHead: head, model.AttrRuns: runs, model.AttrAttempts: model.JoinRunIDs(attempts)}})
		return err
	})
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, CIAcceptUnstored, "head", head, "runs", ids, "err", err)
	}
}

// splitRuns are the ids and the attempts of runs.
func splitRuns(runs []forge.RunAttempt) (ids, attempts []int64) {
	for _, r := range runs {
		ids, attempts = append(ids, r.ID), append(attempts, r.Attempt)
	}
	return ids, attempts
}

// stoppedRuns are the runs ev, a ci_cancelled or ci_cancel_accepted, names; an unequal number of attempts is an error.
func stoppedRuns(ev model.Event) ([]forge.RunAttempt, error) {
	ids, err := model.ParseRunIDs(ev.Attrs[model.AttrRuns])
	if err != nil {
		return nil, err
	}
	attempts, err := model.ParseRunIDs(ev.Attrs[model.AttrAttempts])
	if err != nil {
		return nil, err
	}
	if len(ids) != len(attempts) {
		return nil, fmt.Errorf("attr %s names %d attempts of %d runs", model.AttrAttempts, len(attempts), len(ids))
	}
	runs := make([]forge.RunAttempt, len(ids))
	for i, id := range ids {
		runs[i] = forge.RunAttempt{ID: id, Attempt: attempts[i]}
	}
	return runs, nil
}

func (d *Deps) stoppedCI(ctx context.Context, id model.TaskID) (gate.StoppedHeads, error) {
	return StoppedCI(ctx, d.Store, id)
}

// StoppedCI is what the events of task id in s say about the CI fanind stopped: for each head its newest stop with the
// answers of that head.
func StoppedCI(ctx context.Context, s *store.Store, id model.TaskID) (gate.StoppedHeads, error) {
	cancels, err := s.TaskEventsOfType(ctx, id, model.EventCICancelled)
	if err != nil || len(cancels) == 0 {
		return nil, err
	}
	accepts, err := s.TaskEventsOfType(ctx, id, model.EventCICancelAccepted)
	if err != nil {
		return nil, err
	}
	reruns, err := s.TaskEventsOfType(ctx, id, model.EventCIRerun)
	if err != nil {
		return nil, err
	}
	var heads gate.StoppedHeads
	for _, stop := range slices.Backward(cancels) {
		head := stop.Attrs[model.AttrHead]
		if heads.Of(head).Head != "" {
			continue
		}
		st, err := stopOf(stop, accepts, reruns)
		if err != nil {
			return nil, fmt.Errorf("sched: read the stopped CI of %s on %s: %w", id, head, err)
		}
		heads = append(heads, st)
	}
	return heads, nil
}

// stopOf is the stop a ci_cancelled records with its answers among the task's accepts and reruns.
func stopOf(stop model.Event, accepts, reruns []model.Event) (st gate.StoppedCI, err error) {
	st.Head, st.At = stop.Attrs[model.AttrHead], stop.At
	if st.Head == "" {
		return st, fmt.Errorf("attr %s of %s is missing", model.AttrHead, stop.Type)
	}
	if st.All, err = stoppedRuns(stop); err != nil {
		return st, err
	}
	if accept, ok := answerTo(stop, accepts); ok {
		if st.Runs, err = stoppedRuns(accept); err != nil {
			return st, fmt.Errorf("accepted cancel: %w", err)
		}
	}
	again, ok := answerTo(stop, reruns)
	if !ok {
		return st, nil
	}
	st.Answered = true
	if st.Lost, err = model.ParseRunIDs(again.Attrs[model.AttrLost]); err != nil {
		return st, fmt.Errorf("lost runs: %w", err)
	}
	if st.Rerun, err = model.ParseRunIDs(again.Attrs[model.AttrRuns]); err != nil {
		return st, fmt.Errorf("rerun: %w", err)
	}
	if len(st.Rerun) == 0 {
		return st, nil
	}
	if st.Ended, err = time.Parse(time.RFC3339Nano, again.Attrs[model.AttrStoppedEnd]); err != nil {
		return st, fmt.Errorf("attr %s: %w", model.AttrStoppedEnd, err)
	}
	return st, nil
}

// answerTo is the newest of evs after stop that names the head of stop; ok is false for none.
func answerTo(stop model.Event, evs []model.Event) (ev model.Event, ok bool) {
	for _, ev := range slices.Backward(evs) {
		if ev.Seq > stop.Seq && ev.Attrs[model.AttrHead] == stop.Attrs[model.AttrHead] {
			return ev, true
		}
	}
	return ev, false
}

// rerunStopped starts the runs fanind cancelled on head, the gated one, again, once all of them have ended, and
// records it once. A failure leaves the gate pending, whose next read tries again (SCENARIOS GH-123).
func (s *Scheduler) rerunStopped(ctx context.Context, p config.Project, run model.Run, head string) error {
	if s.d.CIRuns == nil || s.ciRerunning[run.TaskID] {
		return nil
	}
	stopped, err := s.d.stoppedCI(ctx, run.TaskID)
	if err != nil {
		return err
	}
	st := stopped.Of(head)
	if st.Head == "" || st.Answered {
		return nil
	}
	s.ciRerunning[run.TaskID] = true
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		rerun, done, err := s.d.CIRuns.RerunCancelled(ctx, p, st)
		s.post(ctx, func(ctx context.Context) {
			delete(s.ciRerunning, run.TaskID)
			switch {
			case err != nil:
				log.WarnContext(ctx, CIRerunFailed, "head", st.Head, "runs", st.All, "err", err)
				return
			case !done:
				log.InfoContext(ctx, CIRerunNotEnded, "head", st.Head, "runs", st.All)
				return
			}
			ev := model.Event{Type: model.EventCIRerun, Project: p.Name, TaskID: run.TaskID, RunID: run.ID, At: s.d.Clock.Now(),
				Detail: "no run ended only by the cancel on " + st.Head, Attrs: model.Attrs{model.AttrHead: st.Head}}
			if len(rerun.Runs) > 0 {
				ev.Attrs[model.AttrRuns] = model.JoinRunIDs(rerun.Runs)
				ev.Attrs[model.AttrStoppedEnd] = rerun.Ended.UTC().Format(time.RFC3339Nano)
				ev.Detail = "runs " + ev.Attrs[model.AttrRuns] + " on " + st.Head
			}
			if len(rerun.Lost) > 0 {
				ev.Attrs[model.AttrLost] = model.JoinRunIDs(rerun.Lost)
				ev.Detail = "runs " + ev.Attrs[model.AttrLost] + " on " + st.Head + " ended cancelled and do not run again"
			}
			err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, ev)
				return err
			})
			if err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: record the CI rerun of %s: %w", run.TaskID, err))
				return
			}
			log.InfoContext(ctx, CIRerunStarted, "head", st.Head, "runs", rerun.Runs, "lost", rerun.Lost)
		})
	})
	return nil
}
