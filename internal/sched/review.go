package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// The log lines that end a review run (SCENARIOS OC-14) and its cap.
const (
	// ReviewPosted is logged when fanin's review of a PR head posted its verdict.
	ReviewPosted = "sched: fanin review posted"
	// ReviewFailed is logged when fanin's review of a PR head fails; the next gate tick runs it again.
	ReviewFailed = "sched: fanin review failed, the next gate tick runs it again"
	// ReviewOutran is logged when a review ended while the gate was read; the gate reads again (OC-15).
	ReviewOutran = "sched: fanin review ended during the gate read, gate read again"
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
	// ReviewRateHeld is logged when a review met the forge rate hold; it runs again after it and counts no attempt.
	ReviewRateHeld = "sched: review met a forge rate limit, it runs again after the hold"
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
	// Accept posts fanin/review success on head of PR pr for the owner's acceptance of its blockers (SCENARIOS OC-50).
	Accept(ctx context.Context, p config.Project, pr int, head string) error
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
	// Facts are the verdicts fanind computed for the review and stated as facts (SCENARIOS OC-63).
	Facts []model.Fact
	// Reading is what the review read; the zero value records nothing.
	Reading ReviewReading
}

// ReviewReading is what a posted review read, recorded with its review_result (SCENARIOS OC-88).
type ReviewReading struct {
	Kind model.ReviewKind `json:"kind,omitempty"`
	// Earlier is the head a fix-diff, new-part or carried review built on.
	Earlier string `json:"earlier,omitempty"`
	// Decisions is the key of the PR's decisions the review saw.
	Decisions string `json:"decisions,omitempty"`
	// Fallback says why a review after a ready one read the whole PR.
	Fallback string `json:"fallback,omitempty"`
}

// attrs adds the reading's set fields to a.
func (r ReviewReading) attrs(a model.Attrs) {
	for k, v := range map[string]string{model.AttrReviewKind: string(r.Kind), model.AttrEarlierHead: r.Earlier,
		model.AttrDecisionsKey: r.Decisions, model.AttrFallback: r.Fallback} {
		if v != "" {
			a[k] = v
		}
	}
}

// reviewable reports whether res is a head without a review that fanin has not reviewed yet.
func (s *GateControl) reviewable(id model.TaskID, res gate.Result) bool {
	return s.d.Reviewer != nil && res.Verdict == gate.Red && res.Cause == gate.CauseNoReview &&
		s.reviewed[id] != res.Head
}

// reviewedHead is the head fanin reviewed last on task id, "" for none.
func (s *GateControl) reviewedHead(id model.TaskID) string { return s.reviewed[id] }

// reviewOutran reports whether res misses the review of its head only because fanin's review ended after the gate read
// began; reviewed is the task's reviewed head at that read's start (SCENARIOS OC-15).
func (s *GateControl) reviewOutran(id model.TaskID, reviewed string, res gate.Result) bool {
	return res.Verdict == gate.Red && res.Cause == gate.CauseNoReview && res.Head != "" &&
		s.reviewed[id] == res.Head && reviewed != res.Head
}

// reviewFails counts the failed review runs on one head of a task.
type reviewFails struct {
	head string
	n    int
}

// review runs fanin's review of head in the background under a lease, outside the worker slots, one per task at a
// time. A posted verdict gates the PR again at once, a failed run after gate.RetryInterval; the ReviewAttempts-th
// failed run on one head asks the owner. A run that outlives its lease counts as failed (SCENARIOS WD-9).
func (s *GateControl) review(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	if reviewing, err := s.host.hasLease(ctx, run.TaskID, model.LeaseReview); err != nil || reviewing {
		return err
	}
	if s.reviewDrain[run.TaskID] != "" {
		return nil
	}
	if deferred, err := s.host.quotaDefersAgent(ctx, p, run.TaskID); err != nil || deferred {
		return err
	}
	if held, err := s.host.rateHeld(ctx, p, run, gate.TimerRetry); err != nil || held {
		return err
	}
	// A re-gate armed up front starts the review again after a restart; one that fires mid-run starts nothing.
	if err := s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval)); err != nil {
		return err
	}
	result := s.host.reviewResultPath(run, head)
	l, actx, err := s.host.takeLeaseAt(ctx, p, run.TaskID, model.LeaseReview, head, result, func(ctx context.Context) error {
		return s.reviewExpired(ctx, p, run, pr, head)
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	since := s.reviewed[run.TaskID]
	log.InfoContext(ctx, "sched: fanin review started", "pr", pr, "head", head, "since", since)
	lctx, treeFree := ctx, s.host.reviewTreeFree(p.Name)
	s.host.goCounted(actx, log, func(ctx context.Context) {
		began := treeFree(ctx)
		out, err := s.d.Reviewer.Review(ctx, p, run, pr, head, since)
		s.d.Timings.Review(s.d.Clock.Now().Sub(began))
		if err == nil {
			s.host.writeReviewResult(ctx, p, result, run, pr, out)
		}
		// The loop ctx, not the lease's: a cancelled review still hands its lease back (GH-47).
		s.host.post(lctx, func(ctx context.Context) {
			s.reviewReturned(ctx, log, reviewRun{p: p, run: run, pr: pr, head: head, lease: l}, out, err)
		})
	})
	return nil
}

// reviewRun is one review run of a task's head under its lease.
type reviewRun struct {
	p     config.Project
	run   model.Run
	pr    int
	head  string
	lease store.Lease
}

// reviewExpired counts a review that outlived its lease as failed, unless its task has ended (SCENARIOS WD-9).
func (s *GateControl) reviewExpired(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	delete(s.fresh.hold, run.TaskID)
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State.Terminal() {
		return nil
	}
	return s.reviewFailed(ctx, p, run, pr, head, ErrLeaseExpired)
}

// reviewReturned hands the lease of a returned review back on the loop and records its outcome out or its error
// err; a drained review only ends its drain (SCENARIOS GH-47).
func (s *GateControl) reviewReturned(ctx context.Context, log *slog.Logger, r reviewRun, out ReviewOutcome, err error) {
	p, run, pr, head, l := r.p, r.run, r.pr, r.head, r.lease
	delete(s.fresh.hold, run.TaskID)
	drained := s.reviewDrain[run.TaskID] == l.Token
	if drained {
		delete(s.reviewDrain, run.TaskID)
	}
	if ctx.Err() != nil || !s.host.endLease(ctx, l) || s.host.gone(ctx, run.TaskID) {
		if drained && ctx.Err() == nil {
			s.reviewDrained(ctx, p, run.TaskID)
		}
		return
	}
	if err != nil {
		err = s.reviewFailed(ctx, p, run, pr, head, err)
	} else {
		delete(s.reviewFails, run.TaskID)
		delete(s.host.agentOutages(), run.TaskID)
		s.reviewed[run.TaskID] = out.Head
		log.InfoContext(ctx, ReviewPosted, "pr", pr, "head", out.Head)
		err = s.reviewPosted(ctx, p, run, pr, out)
	}
	if err != nil {
		s.keepGateWait(run.TaskID)
		s.host.fail(ctx, err)
	}
}

// keepGateWait marks task id as waiting on its gate when a step failed before it armed the next read, so the
// reconciler reads the gate again and a review retry has a driver.
func (s *GateControl) keepGateWait(id model.TaskID) {
	if _, waits := s.host.gateStates()[id]; !waits {
		s.host.gateStates()[id] = gate.State{}
	}
}

// reviewFailed counts a failed review run on head: the gate retries it after gate.RetryInterval, and the
// ReviewAttempts-th failure on one head moves the task to the owner instead. A head that is not settled counts
// nothing and is read again after gate.WatchInterval.
func (s *GateControl) reviewFailed(ctx context.Context, p config.Project, run model.Run, pr int, head string,
	cause error) error {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	detail := reviewDetail(pr, head, cause)
	if !forgeOutage(cause) {
		delete(s.host.agentOutages(), run.TaskID)
	}
	if errors.Is(cause, review.ErrNotSettled) {
		log.InfoContext(ctx, ReviewWaits, "pr", pr, "head", head, "err", cause)
		return s.reviewEnd(ctx, p, run, model.EventReviewFailed, detail, s.d.Clock.Now().Add(gate.WatchInterval),
			reviewResult{})
	}
	if notice, ok := quota.NoticeOf(cause); ok {
		until, err := s.host.quotaLimited(ctx, p.Name, run.TaskID, run.ID, notice)
		if err != nil {
			return err
		}
		return s.reviewEnd(ctx, p, run, model.EventReviewFailed, detail, until, reviewResult{})
	}
	if held, err := s.reviewRateLimited(ctx, p, run, pr, cause); err != nil || held {
		if err != nil {
			return err
		}
		log.InfoContext(ctx, ReviewRateHeld, "pr", pr, "head", head)
		if err := s.holdAbsorbed(ctx, p, run.TaskID); err != nil {
			return err
		}
		return s.reviewEnd(ctx, p, run, model.EventReviewFailed, detail, time.Time{}, reviewResult{})
	}
	if forgeOutage(cause) {
		return s.reviewOutage(ctx, p, run, head, detail, cause)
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
			reviewResult{verdict: model.ReviewFailed, head: head, note: reviewResultDetail(pr, cause)})
	}
	log.ErrorContext(ctx, ReviewCapped, "pr", pr, "head", head, "attempt", f.n, "err", cause)
	delete(s.reviewFails, run.TaskID)
	failed := reviewResult{verdict: model.ReviewFailed, head: head, note: reviewResultDetail(pr, cause)}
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

// reviewResultDetail is the detail of a review_result event: the PR and the error of a failed run; the head is an attr.
func reviewResultDetail(pr int, err error) string {
	if err == nil {
		return fmt.Sprintf("#%d", pr)
	}
	return fmt.Sprintf("#%d: %v", pr, err)
}

// reviewResult is the outcome a review end records as a review_result event; an empty verdict records none, as
// for a head that was not settled.
type reviewResult struct {
	verdict model.ReviewVerdict
	head    string
	// note is the detail of the review_result event; empty takes the detail of the review end event.
	note string
	// round is the blocker ledger round of PR pr to store with the result; nil stores none.
	round *blockerRound
	// desc is the description fingerprint a round-less not-ready review saw.
	desc string
	// pr is the PR whose stored reviewed description a round-less review sets to desc; zero touches none.
	pr int
	// facts are the facts the review saw; the failed ones are recorded with its result (SCENARIOS OC-63).
	facts []model.Fact
	// reading is what the review read (SCENARIOS OC-88).
	reading ReviewReading
}

// reviewEnd records how a review run ended, its review_result and its findings, each as a review_finding event,
// and, unless due is zero, arms the gate read at due, in one transaction. The round is the task's stored review
// round count plus one.
func (s *GateControl) reviewEnd(ctx context.Context, p config.Project, run model.Run, typ model.EventType,
	detail string, due time.Time, res reviewResult, findings ...model.Finding) error {
	f, err := s.d.Store.DecisionFacts(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the facts of %s: %w", run.TaskID, err)
	}
	round := f.ReviewRounds + 1
	var followUps store.FollowUpTasks
	err = s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
			Detail: detail}); err != nil {
			return err
		}
		if err := appendReviewResult(ctx, tx, p, run, round, detail, res); err != nil {
			return err
		}
		if err := recordFindings(ctx, tx, p, run, findings); err != nil {
			return err
		}
		if followUps, err = saveReviewRound(ctx, tx, p, run, res); err != nil {
			return err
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
	logFollowUps(ctx, s.logFor(p.Name, run.TaskID, run.ID), res.pr, followUps)
	return nil
}

// armRegate arms a gate retry, so the gate reads the PR again when it is due.
func (s *GateControl) armRegate(ctx context.Context, p config.Project, id model.TaskID, due time.Time) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: id, Kind: gate.TimerRetry, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: arm the re-gate of %s after its review: %w", id, err)
	}
	return nil
}

// reviewEarly starts the review of head with a gate turn that waits for CI, when the project reviews in parallel
// and the head has no review yet (SCENARIOS GH-44).
func (s *GateControl) reviewEarly(ctx context.Context, p config.Project, run model.Run, target gate.Target,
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
	return s.host.catchUpThenReview(ctx, p, run, task, target.Number, pr.HeadSHA)
}

// hasReview reports whether pr carries a fanin/review status on its head.
func hasReview(pr forge.PR) bool {
	return slices.ContainsFunc(pr.Checks, func(c forge.Check) bool { return c.Name == gate.ReviewContext && !c.Expected })
}

// endReviews cancels each running review of task id on a head other than keep, "" for all, never the arbiter, when
// the project reviews in parallel; its late result is dropped by its lease token (SCENARIOS GH-45, GH-47, OC-80).
func (s *GateControl) endReviews(ctx context.Context, p config.Project, id model.TaskID, keep string) error {
	if !p.Gate.ReviewParallel {
		return nil
	}
	for token, a := range s.host.inflightLeases() {
		l := a.lease
		if !cancelledReview(l, id, keep) {
			continue
		}
		if _, err := s.d.Store.EndLease(ctx, l); err != nil {
			return fmt.Errorf("sched: end the review lease of task %s: %w", id, err)
		}
		a.cancel()
		delete(s.host.inflightLeases(), token)
		s.reviewDrain[id] = token
		s.logFor(p.Name, id, "").InfoContext(ctx, ReviewCancelled, "head", l.Subject)
	}
	return nil
}

// reviewDrained reads the gate of a gating task again once its cancelled review came back, so the review of its
// current head starts.
func (s *GateControl) reviewDrained(ctx context.Context, p config.Project, id model.TaskID) {
	task, err := s.d.Store.Task(ctx, id)
	if err == nil && task.State == model.TaskGating {
		err = s.armRegate(ctx, p, id, s.d.Clock.Now())
	}
	if err != nil {
		s.host.fail(ctx, fmt.Errorf("sched: gate task %s after its cancelled review: %w", id, err))
	}
}
