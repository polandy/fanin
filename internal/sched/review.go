package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
)

// The log lines that end a review run (SCENARIOS OC-14) and its cap.
const (
	// ReviewPosted is logged when fanin's review of a PR head posted its verdict.
	ReviewPosted = "sched: fanin review posted"
	// ReviewFailed is logged when fanin's review of a PR head fails; the next gate tick runs it again.
	ReviewFailed = "sched: fanin review failed, the next gate tick runs it again"
	// ReviewTimedOut is logged when fanin's review of a PR head ran past review_timeout; it counts as failed.
	ReviewTimedOut = "sched: fanin review timed out, the next gate tick runs it again"
	// ReviewWaits is logged when the head moved since the gate read it; no attempt is counted.
	ReviewWaits = "sched: fanin review waits for the head's checks"
	// ReviewCatchUp is logged when the base was merged into the branch before its review; the review waits for CI.
	ReviewCatchUp = "sched: fanin review waits, the base was merged into the branch"
	// ReviewCatchUpConflict is logged when the base does not merge into the branch; no review runs.
	ReviewCatchUpConflict = "sched: fanin review waits, the base does not merge into the branch"
	// ReviewCapped is logged when the ReviewAttempts-th review run on one head fails; the owner gets the task.
	ReviewCapped = "sched: fanin review failed on every attempt, the owner gets the task"
	// ReviewCancelled is logged when a new head or a nudge back to work cancels a running review (GH-45, GH-47).
	ReviewCancelled = "sched: fanin review cancelled, its head is no longer gated"
	// GoReviews is logged when an owner go's re-gate finds a head without a review and starts fanin's review.
	GoReviews = "sched: go re-gate starts the fanin review"
	// ReviewAttempts caps the failed review runs on one head; the last one hands the task to the owner.
	ReviewAttempts = 3
)

// PRReviewer runs the project's review skill on head, the head of PR pr the gate read, and posts fanin/review from
// its verdict; since is the head fanin reviewed last on the task, "" for none (OC-16). It returns the head it
// reviewed, its verdict and the findings of its comment (SCENARIOS OC-3, QL-14) or review.ErrNotSettled (OC-13).
type PRReviewer interface {
	Review(ctx context.Context, p config.Project, run model.Run, pr int, head, since string) (ReviewOutcome, error)
	// Clear removes the worktree a review of PR pr cut off by a stop left (SCENARIOS RP-22).
	Clear(ctx context.Context, p config.Project, pr int) error
}

// ReviewOutcome is a posted review: the head it reviewed, its verdict and the findings of its comment.
type ReviewOutcome struct {
	Head     string
	Verdict  model.ReviewVerdict
	Findings []model.Finding
	// Blockers are the blockers of the comment's block; nil when it carried none.
	Blockers []model.Blocker
	// Description is the review.Fingerprint of the PR title and body the review saw.
	Description string
}

// reviewable reports whether res is a head without a review that fanin has not reviewed yet.
func (s *Scheduler) reviewable(id model.TaskID, res gate.Result) bool {
	return s.d.Reviewer != nil && res.Verdict == gate.Red && res.Cause == gate.CauseNoReview &&
		s.reviewed[id] != res.Head
}

// reviewFails counts the failed review runs on one head of a task.
type reviewFails struct {
	head string
	n    int
}

// review runs fanin's review of head in the background under a lease, outside the worker slots, one per task at a
// time. A posted verdict gates the PR again at once, a failed run after gate.RetryInterval; the ReviewAttempts-th
// failed run on one head asks the owner. A run that outlives its lease counts as failed (SCENARIOS WD-9).
func (s *Scheduler) review(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	if reviewing, err := s.hasLease(ctx, run.TaskID, model.LeaseReview); err != nil || reviewing {
		return err
	}
	if s.reviewDrain[run.TaskID] != "" {
		return nil
	}
	// A re-gate armed up front starts the review again after a restart; one that fires mid-run starts nothing.
	if err := s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval)); err != nil {
		return err
	}
	result := s.reviewResultPath(run, head)
	l, actx, err := s.takeLeaseAt(ctx, p, run.TaskID, model.LeaseReview, head, result, func(ctx context.Context) error {
		task, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
		}
		if task.State.Terminal() {
			return nil
		}
		return s.reviewFailed(ctx, p, run, pr, head, ErrLeaseExpired)
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	since := s.reviewed[run.TaskID]
	log.InfoContext(ctx, "sched: fanin review started", "pr", pr, "head", head, "since", since)
	lctx := ctx
	s.goCounted(actx, log, func(ctx context.Context) {
		out, err := s.d.Reviewer.Review(ctx, p, run, pr, head, since)
		if err == nil {
			s.writeReviewResult(ctx, p, result, run, pr, out)
		}
		// The loop ctx, not the lease's: a cancelled review still hands its lease back (GH-47).
		s.post(lctx, func(ctx context.Context) {
			drained := s.reviewDrain[run.TaskID] == l.Token
			if drained {
				delete(s.reviewDrain, run.TaskID)
			}
			if ctx.Err() != nil || !s.endLease(ctx, l) || s.gone(ctx, run.TaskID) {
				if drained && ctx.Err() == nil {
					s.reviewDrained(ctx, p, run.TaskID)
				}
				return
			}
			if err != nil {
				err = s.reviewFailed(ctx, p, run, pr, head, err)
			} else {
				delete(s.reviewFails, run.TaskID)
				s.reviewed[run.TaskID] = out.Head
				log.InfoContext(ctx, ReviewPosted, "pr", pr, "head", out.Head)
				err = s.reviewPosted(ctx, p, run, pr, out)
			}
			if err != nil {
				s.keepGateWait(run.TaskID)
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// keepGateWait marks task id as waiting on its gate when a step failed before it armed the next read, so the
// reconciler reads the gate again and a review retry has a driver.
func (s *Scheduler) keepGateWait(id model.TaskID) {
	if _, waits := s.gates[id]; !waits {
		s.gates[id] = gate.State{}
	}
}

// reviewFailed counts a failed review run on head: the gate retries it after gate.RetryInterval, and the
// ReviewAttempts-th failure on one head moves the task to the owner instead. A head that is not settled counts
// nothing and is read again after gate.WatchInterval.
func (s *Scheduler) reviewFailed(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	cause error) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	detail := reviewDetail(pr, head, cause)
	if errors.Is(cause, review.ErrNotSettled) {
		log.InfoContext(ctx, ReviewWaits, "pr", pr, "head", head, "err", cause)
		return s.reviewEnd(ctx, p, run, model.EventReviewFailed, detail, s.d.Clock.Now().Add(gate.WatchInterval),
			reviewResult{})
	}
	typ, msg := model.EventReviewFailed, ReviewFailed
	if errors.Is(cause, headless.ErrTimeout) {
		typ, msg = model.EventReviewTimedOut, ReviewTimedOut
	}
	f := s.reviewFails[run.TaskID]
	if f.head != head {
		f = reviewFails{head: head}
	}
	f.n++
	if f.n < ReviewAttempts {
		log.ErrorContext(ctx, msg, "pr", pr, "head", head, "attempt", f.n, "err", cause)
		s.reviewFails[run.TaskID] = f
		return s.reviewEnd(ctx, p, run, typ, detail, s.d.Clock.Now().Add(gate.RetryInterval),
			reviewResult{verdict: model.ReviewFailed, head: head})
	}
	log.ErrorContext(ctx, ReviewCapped, "pr", pr, "head", head, "attempt", f.n, "err", cause)
	delete(s.reviewFails, run.TaskID)
	failed := reviewResult{verdict: model.ReviewFailed, head: head}
	if err := s.reviewEnd(ctx, p, run, typ, detail, time.Time{}, failed); err != nil {
		return err
	}
	return s.gateBroken(ctx, p, run, pr, fmt.Sprintf("fanin review of head %s failed %d of %d times; review it "+
		"by hand or post %s on the head: %v", head, f.n, ReviewAttempts, gate.ReviewContext, cause))
}

// reviewDetail is the detail of a review end event: the PR and head, then the error of a failed run.
func reviewDetail(pr int, head string, err error) string {
	if err == nil {
		return fmt.Sprintf("#%d head %s", pr, head)
	}
	return fmt.Sprintf("#%d head %s: %v", pr, head, err)
}

// reviewResult is the outcome a review end records as a review_result event; an empty verdict records none, as
// for a head that was not settled.
type reviewResult struct {
	verdict model.ReviewVerdict
	head    string
	// round is the blocker ledger round of PR pr to store with the result; nil stores none.
	round *blockerRound
	// pr is the PR whose stored reviewed description a round-less review clears; zero touches none.
	pr int
}

// reviewEnd records how a review run ended, its review_result and its findings, each as a review_finding event,
// and, unless due is zero, arms the gate read at due, in one transaction. The round is the review_result count
// of the task plus one.
func (s *Scheduler) reviewEnd(ctx context.Context, p config.Project, run model.Run, typ model.EventType,
	detail string, due time.Time, res reviewResult, findings ...model.Finding) error {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	round := 1
	for _, ev := range evs {
		if ev.Type == model.EventReviewResult {
			round++
		}
	}
	err = s.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
			Detail: detail}); err != nil {
			return err
		}
		if res.verdict != "" {
			attrs := model.Attrs{model.AttrVerdict: string(res.verdict), model.AttrRound: strconv.Itoa(round),
				model.AttrHead: res.head}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewResult, Project: p.Name,
				TaskID: run.TaskID, RunID: run.ID, Detail: detail, Attrs: attrs}); err != nil {
				return err
			}
		}
		for _, f := range findings {
			d, err := json.Marshal(f)
			if err != nil {
				return fmt.Errorf("encode finding %q: %w", f.Rule, err)
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: p.Name,
				TaskID: run.TaskID, RunID: run.ID, Detail: string(d)}); err != nil {
				return err
			}
		}
		if res.round != nil {
			task, err := tx.Task(ctx, run.TaskID)
			if err != nil {
				return err
			}
			if _, err := tx.SaveBlockers(ctx, task, res.round.pr, res.round.out.Ledger,
				res.round.out.FollowUps, res.round.out.Progress); err != nil {
				return err
			}
			if err := tx.SaveDescriptionSeen(ctx, p.Name, res.round.pr, res.round.desc); err != nil {
				return err
			}
		}
		if res.round == nil && res.pr != 0 {
			if err := tx.SaveDescriptionSeen(ctx, p.Name, res.pr, ""); err != nil {
				return err
			}
		}
		if due.IsZero() {
			return nil
		}
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerRetry, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the end of the review of %s: %w", run.TaskID, err)
	}
	return nil
}

// armRegate arms a gate retry, so the gate reads the PR again when it is due.
func (s *Scheduler) armRegate(ctx context.Context, p config.Project, id model.TaskID, due time.Time) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: id, Kind: gate.TimerRetry, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: arm the re-gate of %s after its review: %w", id, err)
	}
	return nil
}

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
	if running, err := s.hasLease(ctx, run.TaskID, kind); err != nil || running {
		return err
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	s.catchingUp[run.TaskID] = true
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		cur, err := r.PR(ctx, target.Repo, target.Number)
		var rep hygiene.Report
		if err == nil {
			rep, err = s.d.Hygiene.Tidy(ctx, p, task, cur)
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.catchingUp, run.TaskID)
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err != nil:
				err = s.askOwner(ctx, p, run, HygieneFailedDetail+ref+": "+err.Error())
			case rep.Merged:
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
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: catch up the branch of %s before its %s: %w", run.TaskID, kind, err))
			}
		})
	})
	return nil
}

// reviewEarly starts the review of head with a gate turn that waits for CI, when the project reviews in parallel
// and the head has no review yet (SCENARIOS GH-44).
func (s *Scheduler) reviewEarly(ctx context.Context, p config.Project, run model.Run, target gate.Target,
	pr forge.PR) error {
	id := run.TaskID
	if !p.Gate.ReviewParallel || s.d.Reviewer == nil || target.Kind != forge.KindGitHub || pr.HeadSHA == "" ||
		s.reviewed[id] == pr.HeadSHA || s.reviewDrain[id] != "" || hasReview(pr) {
		return nil
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	if task.State != model.TaskGating {
		return nil
	}
	return s.catchUpThenReview(ctx, p, run, task, target.Number, pr.HeadSHA)
}

// hasReview reports whether pr carries a fanin/review status on its head.
func hasReview(pr forge.PR) bool {
	return slices.ContainsFunc(pr.Checks, func(c forge.Check) bool { return c.Name == gate.ReviewContext && !c.Expected })
}

// endReviews cancels each running review of task id on a head other than keep, "" for all, when the project
// reviews in parallel; its late result is dropped by its lease token (SCENARIOS GH-45, GH-47).
func (s *Scheduler) endReviews(ctx context.Context, p config.Project, id model.TaskID, keep string) error {
	if !p.Gate.ReviewParallel {
		return nil
	}
	for token, a := range s.inflight {
		l := a.lease
		if l.TaskID != id || l.Kind != model.LeaseReview || (keep != "" && l.Subject == keep) {
			continue
		}
		if _, err := s.d.Store.EndLease(ctx, l); err != nil {
			return fmt.Errorf("sched: end the review lease of task %s: %w", id, err)
		}
		a.cancel()
		delete(s.inflight, token)
		s.reviewDrain[id] = token
		s.logFor(p.Name, id, "").InfoContext(ctx, ReviewCancelled, "head", l.Subject)
	}
	return nil
}

// reviewDrained reads the gate of a gating task again once its cancelled review came back, so the review of its
// current head starts.
func (s *Scheduler) reviewDrained(ctx context.Context, p config.Project, id model.TaskID) {
	task, err := s.d.Store.Task(ctx, id)
	if err == nil && task.State == model.TaskGating {
		err = s.armRegate(ctx, p, id, s.d.Clock.Now())
	}
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: gate task %s after its cancelled review: %w", id, err))
	}
}
