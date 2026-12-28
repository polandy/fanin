package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The details and limits of the arbiter and its escalation ladder (SCENARIOS OC-31 to OC-37).
const (
	// ArbiterParkedDetail is the task detail of a PR parked on the arbiter's ruling or after the last rung.
	ArbiterParkedDetail = "parked on the arbiter's ruling: "
	// ArbiterFailedDetail joins a stall detail with the error of the arbiter that could not rule on it.
	ArbiterFailedDetail = "; the arbiter failed: "
	// MaxDisputeRulings is how many rulings a task takes on a worker's dispute; later disputes go to the review.
	MaxDisputeRulings = 3
	// arbiterSubject is the subject of the arbiter's lease.
	arbiterSubject = "arbiter"
)

// Arbiter rules on the blockers of a stuck or disputed review with a fresh agent of its own.
type Arbiter interface {
	// Rule returns the arbiter's ruling on every open blocker of in.Ledger; an unreadable answer is an error.
	Rule(ctx context.Context, p config.Project, run model.Run, in arbiter.Input) (arbiter.Result, error)
}

// arbiterCall is one arbiter run of a task: why it was called and what it may move.
type arbiterCall struct {
	pr        int
	why       string
	escalated bool
}

// arbitrate runs the arbiter in the background under a review lease, outside the worker slots. An escalation that
// the arbiter cannot rule on goes to the owner as it did without one (fail closed); a failed dispute reads the gate
// again.
func (s *Scheduler) arbitrate(ctx context.Context, p config.Project, run model.Run, call arbiterCall) error {
	if held, err := s.hasLease(ctx, run.TaskID, model.LeaseReview); err != nil || held {
		return err
	}
	if deferred, err := s.quotaDefersAgent(ctx, p, run.TaskID); err != nil || deferred {
		return err
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	list, _, err := s.d.Store.BlockerLedger(ctx, p.Name, call.pr)
	if err != nil {
		return fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, call.pr, err)
	}
	var claim string
	if run.Result != nil {
		claim = run.Result.Text
	}
	in := arbiter.Input{Task: cmp.Or(task.Prompt, task.Title), Base: p.Base, Head: run.Branch, Ledger: list, Claim: claim}
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeaseReview, arbiterSubject, func(ctx context.Context) error {
		t, err := s.d.Store.Task(ctx, run.TaskID)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
		}
		if t.State.Terminal() {
			return nil
		}
		return s.arbiterFailed(ctx, p, run, call, ErrLeaseExpired)
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: arbiter started", "pr", call.pr, "escalated", call.escalated)
	s.goCounted(actx, log, func(ctx context.Context) {
		res, err := s.d.Arbiter.Rule(ctx, p, run, in)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) || s.gone(ctx, run.TaskID) {
				return
			}
			if err != nil {
				err = s.arbiterFailed(ctx, p, run, call, err)
			} else {
				err = s.arbiterAnswered(ctx, p, run, task, call, res)
			}
			if err != nil {
				s.fail(ctx, err)
			}
		})
	})
	return nil
}

// arbiterFailed handles an arbiter run that gave no ruling: an escalation goes to the owner with the arbiter's error,
// a dispute leaves the task gating and arms a gate_retry due at once (SCENARIOS OC-37, OC-80).
func (s *Scheduler) arbiterFailed(ctx context.Context, p config.Project, run model.Run, call arbiterCall,
	cause error) error {
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: arbiter failed", "pr", call.pr, "err", cause)
	if limited, err := s.quotaAgent(ctx, p, run, cause); err != nil || limited {
		return err
	}
	if !call.escalated {
		return s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now())
	}
	return s.toOwner(ctx, p, run, model.TaskNeedsOwner, model.StopOther, call.why+ArbiterFailedDetail+cause.Error())
}

// arbiterRulings counts the arbiter's rulings on the task so far.
func (s *Scheduler) arbiterRulings(ctx context.Context, id model.TaskID) (int, error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("sched: read the facts of %s: %w", id, err)
	}
	return f.ArbiterRulings, nil
}

// arbiterAnswered applies a ruling: it stores the ledger, the follow-up tasks and the arbiter_ruled event in one
// transaction, then parks the PR for the owner's part of it or takes the next rung of the ladder.
func (s *Scheduler) arbiterAnswered(ctx context.Context, p config.Project, run model.Run, task model.Task,
	call arbiterCall, res arbiter.Result) error {
	auth, err := arbiter.ParseAuthority(p.Arbiter)
	if err != nil {
		return err
	}
	list, prog, err := s.d.Store.BlockerLedger(ctx, p.Name, call.pr)
	if err != nil {
		return fmt.Errorf("sched: read the blocker ledger of %s#%d: %w", p.Name, call.pr, err)
	}
	prior, err := s.arbiterRulings(ctx, run.TaskID)
	if err != nil {
		return err
	}
	n := prior + 1
	ap := arbiter.Apply(auth, list, res)
	prog.Stalled = 0
	open := openBlocking(ap.Ledger)
	rung := arbiter.RungPark
	if len(ap.Ask) == 0 && call.escalated && len(open) > 0 {
		runs, err := s.d.Store.Runs(ctx, run.TaskID)
		if err != nil {
			return fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
		}
		splits := slices.ContainsFunc(open[1:], splittable)
		rung = arbiter.Next(arbiter.State{Rulings: n, Independent: res.Independent && splits, OpenBlocking: len(open),
			RunsLeft: len(runs) < p.Budgets.MaxRunsPerTask})
	}
	followUps := ap.Downgraded
	if rung == arbiter.RungSplit {
		for i := range ap.Ledger {
			b := &ap.Ledger[i]
			if b.Open() && b.Class.Blocking() && b.ID != open[0].ID && splittable(*b) {
				b.Class = model.BlockerFollowUp
				followUps = append(followUps, *b)
			}
		}
		open = openBlocking(ap.Ledger)
	}
	detail := fmt.Sprintf("arbiter ruled %d (%s): %s", n, auth, rulingsLine(res))
	var queued store.FollowUpTasks
	save := func(ctx context.Context, tx *store.Tx, next string) error {
		var err error
		if queued, err = tx.SaveBlockers(ctx, task, call.pr, ap.Ledger, followUps, prog); err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventArbiterRuled, Project: p.Name, TaskID: task.ID,
			RunID: run.ID, Detail: detail + next})
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	switch {
	case len(ap.Ask) > 0 || rung == arbiter.RungPark && call.escalated && len(open) > 0:
		if err := s.parkKeeping(ctx, p, run, model.StopBlocker, func(ctx context.Context, tx *store.Tx) (string, error) {
			if err := save(ctx, tx, " -> park"); err != nil {
				return "", err
			}
			_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: run.TaskID, RunID: run.ID,
				Kind: model.QuestionBlocker, Cause: model.StopBlocker, AllowText: true, Arbiter: true, Question: arbiterQuestion(p.Name, call.pr, ap, open, res),
				Options: blockerOptions, Recommended: recommendation(ap.Ask)})
			return ArbiterParkedDetail + openIDs(ap.Ledger), err
		}); err != nil {
			return err
		}
		logFollowUps(ctx, log, call.pr, queued)
		return nil
	case rung == arbiter.RungPark:
		log.InfoContext(ctx, "sched: arbiter ruled", "pr", call.pr, "detail", detail)
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := save(ctx, tx, ""); err != nil {
				return err
			}
			// The task stays gating: a review that waited for this lease starts on the next read (OC-80).
			_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerRetry,
				DueAt: s.d.Clock.Now()})
			return err
		})
		if err != nil {
			return err
		}
		logFollowUps(ctx, log, call.pr, queued)
		return nil
	}
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return save(ctx, tx, " -> "+string(rung))
	}); err != nil {
		return err
	}
	log.InfoContext(ctx, "sched: arbiter ruled", "pr", call.pr, "detail", detail, "rung", rung)
	logFollowUps(ctx, log, call.pr, queued)
	opts := handOpts{notes: []string{arbiterNote(ap.Ledger, open)}}
	if s.canUpgrade(p, task) {
		opts.upgrade = true
	}
	return s.handOverWith(ctx, p, run, fmt.Sprintf("arbiter ruled on %s", openIDs(ap.Ledger)), model.RolloverArbiter,
		model.TaskPaused, opts)
}

// canUpgrade reports whether a fresh worker of task can start on the project's upgrade model.
func (s *Scheduler) canUpgrade(p config.Project, task model.Task) bool {
	if !s.upgradeDiffers(p, task) {
		return false
	}
	wp := p
	wp.WorkerKind, wp.Model = cmp.Or(task.WorkerKind, p.WorkerKind), cmp.Or(task.ProjectModel, p.Model)
	_, err := s.chooseModel(wp, diagnosisTask(task), "")
	return err == nil
}

// splittable reports whether a split may move b into a follow-up task: it has a valid impact and is not pinned,
// so never critical and never one fanind raised itself (SCENARIOS VF-67).
func splittable(b model.Blocker) bool { return b.Impact.Valid() && !ledger.Pinned(b) }

// openBlocking lists the open blocking blockers of l.
func openBlocking(l []model.Blocker) []model.Blocker {
	var out []model.Blocker
	for _, b := range l {
		if b.Open() && b.Class.Blocking() {
			out = append(out, b)
		}
	}
	return out
}

// recommendation is the option the arbiter recommends: option 1 (accept) when the owner decides only downgrades, else 0 (fix).
func recommendation(ask []arbiter.Ruling) int {
	if len(ask) == 0 {
		return 0
	}
	for _, r := range ask {
		if r.Verdict != arbiter.VerdictDowngraded {
			return 0
		}
	}
	return 1
}

// rulingsLine lists the rulings of res, such as "confirmed B1; downgraded B2".
func rulingsLine(res arbiter.Result) string {
	var parts []string
	for _, r := range res.Rulings {
		parts = append(parts, fmt.Sprintf("%s %s", r.Verdict, r.ID))
	}
	return strings.Join(parts, "; ")
}

// arbiterNote is the open note of the fresh worker after a ruling: the blockers that stand with their tests.
func arbiterNote(l, open []model.Blocker) string {
	var lines []string
	for _, b := range open {
		lines = append(lines, fmt.Sprintf("%s: %s (done when: %s)", b.ID, b.Summary, b.Acceptance))
	}
	return "The arbiter ruled on the stuck review; fix exactly these blockers and meet their acceptance tests:\n" +
		strings.Join(lines, "\n")
}

// arbiterQuestion is the owner's question after a ruling: the points the owner decides, then the blockers that
// stand, each with the arbiter's reason and acceptance test.
func arbiterQuestion(project string, pr int, ap arbiter.Applied, open []model.Blocker, res arbiter.Result) string {
	byID := map[string]arbiter.Ruling{}
	for _, r := range res.Rulings {
		byID[r.ID] = r
	}
	var lines []string
	for _, r := range ap.Ask {
		for _, b := range ap.Ledger {
			if b.ID == r.ID {
				lines = append(lines, fmt.Sprintf("%s: %s (evidence: %s) - arbiter: %s: %s", b.ID, b.Summary,
					b.Evidence, r.Verdict, r.Reason))
			}
		}
	}
	for _, b := range open {
		if r, ok := byID[b.ID]; ok && r.Verdict == arbiter.VerdictConfirmed {
			lines = append(lines, fmt.Sprintf("%s: %s (evidence: %s) - arbiter confirmed; done when: %s", b.ID,
				b.Summary, b.Evidence, b.Acceptance))
		}
	}
	return fmt.Sprintf("%s: the arbiter ruled on the review of PR #%d; your decision:\n%s", project, pr,
		strings.Join(lines, "\n"))
}

// disputed reports whether the worker disputes an open blocking blocker of the ledger and the task may still take
// a ruling on it. A run without a report has disputed nothing yet; the next round reads the report.
func (s *Scheduler) disputed(ctx context.Context, run model.Run, l []model.Blocker) (bool, error) {
	if s.d.Arbiter == nil || run.Result == nil || len(arbiter.Disputed(run.Result.Text, l)) == 0 {
		return false, nil
	}
	n, err := s.arbiterRulings(ctx, run.TaskID)
	return n < MaxDisputeRulings, err
}

// superseded reports whether run ended or a later run took over from it, as after a handover or a park while the
// gate read was in flight.
func (s *Scheduler) superseded(ctx context.Context, run model.Run) (bool, error) {
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if len(runs) == 0 {
		return false, nil
	}
	last := runs[len(runs)-1]
	return last.ID != run.ID || last.State.Terminal(), nil
}

// leftGating reports whether the task moved out of gating (to the owner, say) while its gate read was under way.
func (s *Scheduler) leftGating(ctx context.Context, id model.TaskID) (bool, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", id, err)
	}
	return task.State != model.TaskGating, nil
}

// staleGate reports whether a gate step no longer applies: its run was superseded or its task left gating.
func (s *Scheduler) staleGate(ctx context.Context, run model.Run) (bool, error) {
	if superseded, err := s.superseded(ctx, run); err != nil || superseded {
		return superseded, err
	}
	return s.leftGating(ctx, run.TaskID)
}

// cancelledReview reports whether endReviews cancels lease l: a review of task id on a head other than keep, "" for
// all. The arbiter's lease is never one: its ruling reads the gate again itself (SCENARIOS OC-80).
func cancelledReview(l store.Lease, id model.TaskID, keep string) bool {
	return l.TaskID == id && l.Kind == model.LeaseReview && l.Subject != arbiterSubject &&
		(keep == "" || l.Subject != keep)
}
