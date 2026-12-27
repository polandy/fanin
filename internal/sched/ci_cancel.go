package sched

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The log lines of the CI fanind stops on a head its review sent back (SCENARIOS GH-121, GH-123).
const (
	CIStopped       = "sched: review sent the head back, its CI runs are cancelled"
	CIStopSkipped   = "sched: CI runs of the sent back head not cancelled"
	CICancelFailed  = "sched: CI run not cancelled, it runs on"
	CIRerunStarted  = "sched: CI runs fanind cancelled run again"
	CIRerunFailed   = "sched: CI runs fanind cancelled not started again, the next gate read tries again"
	CIRerunNotEnded = "sched: a CI run fanind cancelled has not ended, the next gate read tries again"
)

// CIRuns stops the workflow runs of a PR head and starts them again (SCENARIOS GH-121 to GH-123).
type CIRuns interface {
	// ActiveRuns returns the pull_request runs of head that have not ended; none when head is no longer the head of
	// PR pr or p's forge cannot cancel runs.
	ActiveRuns(ctx context.Context, p config.Project, pr int, head string) ([]int64, error)
	// CancelRun cancels one run; a run that has ended is no error.
	CancelRun(ctx context.Context, p config.Project, id int64) error
	// RerunCancelled reruns those of ids that only the cancel sent at stop ended on head and returns them; done is false,
	// and nothing is rerun, while one of ids has not ended.
	RerunCancelled(ctx context.Context, p config.Project, head string, ids []int64, stop time.Time) (rerun CIRerun,
		done bool, err error)
}

// CIRerun is the runs started again after a cancel and when the last of their stopped attempts ended by the forge's
// clock: a check of the new attempt started after it.
type CIRerun struct {
	Runs  []int64
	Ended time.Time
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
		ids, err := s.d.CIRuns.ActiveRuns(ctx, p, pr, head)
		s.post(ctx, func(ctx context.Context) {
			if err == nil && len(ids) > 0 && ctx.Err() == nil {
				err = s.cancelRuns(ctx, p, run, head, ids)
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
	if err != nil || stopped.Head == head {
		return "", err
	}
	return head, nil
}

// needsCommit reports whether b is open and only a new commit resolves it: a follow-up has its own task, a
// description blocker an edit of the PR text.
func needsCommit(b model.Blocker) bool {
	return b.Open() && b.Class != model.BlockerDescription && b.Class != model.BlockerFollowUp
}

// cancelRuns records the cancel of ids, then cancels them off the loop, unless the task has left its worker.
func (s *Scheduler) cancelRuns(ctx context.Context, p config.Project, run model.Run, head string, ids []int64) error {
	stored := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		task, err := tx.Task(ctx, run.TaskID)
		if err != nil || task.State != model.TaskRunning && task.State != model.TaskQueued {
			return err
		}
		stored = true
		runs := model.JoinRunIDs(ids)
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventCICancelled, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, At: s.d.Clock.Now(), Detail: "runs " + runs + " on " + head,
			Attrs: model.Attrs{model.AttrHead: head, model.AttrRuns: runs}})
		return err
	})
	if err != nil || !stored {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, CIStopped, "head", head, "runs", ids)
	s.goCounted(ctx, log, func(ctx context.Context) {
		for _, id := range ids {
			if err := s.d.CIRuns.CancelRun(ctx, p, id); err != nil {
				log.WarnContext(ctx, CICancelFailed, "head", head, "ci_run", id, "err", err)
			}
		}
	})
	return nil
}

func (d *Deps) stoppedCI(ctx context.Context, id model.TaskID) (gate.StoppedCI, error) {
	return StoppedCI(ctx, d.Store, id)
}

// StoppedCI is what the events of task id in s say about the CI fanind stopped last; the zero value for none.
func StoppedCI(ctx context.Context, s *store.Store, id model.TaskID) (gate.StoppedCI, error) {
	var st gate.StoppedCI
	cancels, err := s.TaskEventsOfType(ctx, id, model.EventCICancelled)
	if err != nil || len(cancels) == 0 {
		return st, err
	}
	last := cancels[len(cancels)-1]
	st.Head, st.At = last.Attrs[model.AttrHead], last.At
	if st.Runs, err = model.ParseRunIDs(last.Attrs[model.AttrRuns]); err != nil {
		return st, fmt.Errorf("sched: read the stopped CI of %s: %w", id, err)
	}
	reruns, err := s.TaskEventsOfType(ctx, id, model.EventCIRerun)
	if err != nil || len(reruns) == 0 || reruns[len(reruns)-1].Seq < last.Seq {
		return st, err
	}
	again := reruns[len(reruns)-1]
	st.Answered = true
	if st.Rerun, err = model.ParseRunIDs(again.Attrs[model.AttrRuns]); err != nil {
		return st, fmt.Errorf("sched: read the rerun CI of %s: %w", id, err)
	}
	if len(st.Rerun) == 0 {
		return st, nil
	}
	if st.Ended, err = time.Parse(time.RFC3339Nano, again.Attrs[model.AttrStoppedEnd]); err != nil {
		return st, fmt.Errorf("sched: read the end of the stopped CI of %s: attr %s: %w", id, model.AttrStoppedEnd, err)
	}
	return st, nil
}

// rerunStopped starts the runs fanind cancelled on the gated head again, once all of them have ended, and records it
// once. A failure leaves the gate pending, whose next read tries again (SCENARIOS GH-123).
func (s *Scheduler) rerunStopped(ctx context.Context, p config.Project, run model.Run) error {
	if s.d.CIRuns == nil || s.ciRerunning[run.TaskID] {
		return nil
	}
	st, err := s.d.stoppedCI(ctx, run.TaskID)
	if err != nil || st.Answered {
		return err
	}
	s.ciRerunning[run.TaskID] = true
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		rerun, done, err := s.d.CIRuns.RerunCancelled(ctx, p, st.Head, st.Runs, st.At)
		s.post(ctx, func(ctx context.Context) {
			delete(s.ciRerunning, run.TaskID)
			switch {
			case err != nil:
				log.WarnContext(ctx, CIRerunFailed, "head", st.Head, "runs", st.Runs, "err", err)
				return
			case !done:
				log.InfoContext(ctx, CIRerunNotEnded, "head", st.Head, "runs", st.Runs)
				return
			}
			ev := model.Event{Type: model.EventCIRerun, Project: p.Name, TaskID: run.TaskID, RunID: run.ID, At: s.d.Clock.Now(),
				Detail: "no run ended only by the cancel on " + st.Head, Attrs: model.Attrs{model.AttrHead: st.Head}}
			if len(rerun.Runs) > 0 {
				ev.Attrs[model.AttrRuns] = model.JoinRunIDs(rerun.Runs)
				ev.Attrs[model.AttrStoppedEnd] = rerun.Ended.UTC().Format(time.RFC3339Nano)
				ev.Detail = "runs " + ev.Attrs[model.AttrRuns] + " on " + st.Head
			}
			err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, ev)
				return err
			})
			if err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: record the CI rerun of %s: %w", run.TaskID, err))
				return
			}
			log.InfoContext(ctx, CIRerunStarted, "head", st.Head, "runs", rerun.Runs)
		})
	})
	return nil
}
