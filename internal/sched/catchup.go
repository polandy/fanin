package sched

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
)

// ReviewLeaseWaits is logged when a review or verify is due while a lease of its kind runs; that lease's end reads the
// gate again (OC-80).
const ReviewLeaseWaits = "sched: fanin review waits for the running lease of its kind, its end reads the gate again"

// catchUpThenReview merges the base into the branch when it is behind, in the background, before the review: a
// merge is a new head whose CI must finish first, so the review waits for it and reviews the merged head once
// (SCENARIOS OC-21). Without Hygiene the review starts at once.
func (s *Scheduler) catchUpThenReview(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head string) error {
	return s.catchUpThen(ctx, p, run, task, pr, head, model.LeaseReview, s.review)
}

// catchUpThen is catchUpThenReview for any background run: start runs once the branch is current, unless a lease of
// kind is held.
func (s *Scheduler) catchUpThen(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
	head string, kind model.LeaseKind, start func(context.Context, config.Project, model.Run, int, string) error) error {
	if s.d.Hygiene == nil || s.d.Gates == nil {
		return start(ctx, p, run, pr, head)
	}
	if s.catchingUp[run.TaskID] {
		return nil
	}
	if running, err := s.hasLease(ctx, run.TaskID, kind); err != nil {
		return err
	} else if running {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, ReviewLeaseWaits, "pr", pr, "head", head, "kind", kind)
		return nil
	}
	ref := "#" + strconv.Itoa(pr)
	if waits, err := s.awaitTree(ctx, p, run, ref, gate.TimerRetry); waits || err != nil {
		return err
	}
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	s.catchingUp[run.TaskID] = true
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		cur, err := r.PR(ctx, target.Repo, target.Number)
		var rep hygiene.Report
		if err == nil {
			rep, err = s.d.Hygiene.Tidy(ctx, OnTaskHost(p, task), task, cur)
		}
		s.noteTidied(ctx, p, run, cur.HeadSHA, rep, err)
		s.post(ctx, func(ctx context.Context) {
			delete(s.catchingUp, run.TaskID)
			delete(s.treeWaits, run.TaskID)
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			tidied := s.hygieneRead(run.TaskID, err)
			switch {
			case errors.Is(err, hygiene.ErrStatus):
				err = s.treeUnread(ctx, p, run, ref, gate.TimerRetry, err)
			case err != nil:
				err = s.catchUpFailed(ctx, p, run, ref, head, err)
			case rep.InUse != nil:
				err = s.treeInUse(ctx, p, run, ref, gate.TimerRetry, *rep.InUse)
			case rep.Merged:
				s.madeMerge(run.TaskID, rep.Commit)
				log.InfoContext(ctx, ReviewCatchUp, "pr", pr, "head", head)
				err = s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now())
			case rep.Conflict:
				log.InfoContext(ctx, ReviewCatchUpConflict, "pr", pr, "head", head)
				err = s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.WatchInterval))
			case cur.HeadSHA != head:
				err = s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now())
			default:
				err = start(ctx, p, run, pr, head)
			}
			err = s.endIdleOutage(ctx, run.TaskID, kind, tidied, err)
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: catch up the branch of %s before its %s: %w", run.TaskID, kind, err))
			}
		})
	})
	return nil
}
