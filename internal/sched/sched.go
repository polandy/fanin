// Package sched is fanind's event loop: it fills each project's slots with workers, watches them and ends the
// ones that stop answering (spec: docs/dev/spec/sched.md).
package sched

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Scheduler is the reactor of store events, runtime events and due timers. Only Run's goroutine touches it.
type Scheduler struct {
	d         Deps
	projects  []config.Project
	queueView queueBoard
	// cursor is the lowest of cursors: each project's last applied store event (SCENARIOS FP-10).
	cursor       int64
	cursors      map[string]int64
	savedCursors map[string]int64
	// errHold is each project a failed step holds until.
	errHold map[string]time.Time
	watched map[model.RunID]*watch
	// spawning holds the cancel of each run's worker start in flight, closing the runs whose worker close is.
	spawning map[model.RunID]context.CancelFunc
	closing  map[model.RunID]bool
	// salvaging: running salvage jobs by cancelled task (SP-36). salvageTries: resumed salvages that failed to start (SP-42).
	salvaging    map[model.TaskID]bool
	salvageTries map[model.TaskID]int
	budgets      budgetPass
	// changed caches the changed files of each active PR, read off the loop (SCENARIOS CH-25, CH-41).
	changed map[prKey]prFiles
	// hintsRead is set once the open scope questions were weighed against the current scope modes (SCENARIOS SC-60).
	hintsRead bool
	// stopped are the projects a consumed pause holds until they are resumed.
	stopped map[string]bool
	retryAt time.Time
	// retentionAt is when the next telemetry retention pass (OB-17) runs; zero runs it at the first step.
	retentionAt time.Time
	// gates is the gate episode of each gating analysis task; busy marks a turn in flight.
	gates map[model.TaskID]gate.State
	// netDown tracks the spawn network outage of each task (SCENARIOS SP-32).
	netDown map[model.TaskID]netOutage
	// hygieneDown tracks the forge network outage a task's PR hygiene met (SCENARIOS PH-14).
	hygieneDown map[model.TaskID]netOutage
	// treeWaits marks a task whose PR hygiene waits until its worker stops working in the worktree (SCENARIOS PH-21).
	treeWaits map[model.TaskID]bool
	// agentDown tracks the forge network outage a task's reviews, verifies and catch-ups met (SCENARIOS GH-112).
	agentDown map[model.TaskID]netOutage
	busy      map[model.TaskID]turnState
	// slotWaits are the gate returns waiting for a slot (CH-10), drainHeld those a drain holds back (RP-42).
	slotWaits, drainHeld map[model.TaskID]*slotWait
	// held is a merge a hold paused.
	held map[model.TaskID]mergeJob
	// MergeQueue owns the merge state (spec: docs/dev/spec/sched.md, Components).
	MergeQueue
	// GateControl owns the gate and review state (spec: docs/dev/spec/sched.md, Components).
	GateControl
	// stuckReads: MG-16 reads the gate.
	stuckReads   map[model.TaskID]bool
	heads        headState
	logs         ciLogs                  // the failed CI logs read for each task's newest verdict (GH-114)
	scopeChecked map[model.TaskID]bool   // tasks whose token scope was checked at gate start (MG-28)
	scopeOwed    map[model.TaskID]bool   // widened scopes a rate limit kept from being posted (GH-106)
	retries      retryState              // pre-go and merge retries and their backoffs (MG-22, RP-27)
	descReview   map[model.TaskID]string // OC-30: description fingerprint seen
	// accepting is the head whose owner-accepted fanin/review status is being posted, per task (SCENARIOS OC-50).
	accepting map[model.TaskID]string
	// catchingUp marks the tasks whose branch is being caught up with the base before its review (SCENARIOS OC-21).
	catchingUp map[model.TaskID]bool
	// asides is the pending step off the loop that settles each task's go, asideSeq the last number given (MG-43).
	asides   map[model.TaskID]uint64
	asideSeq uint64
	// deployDrainUntil is the deadline of the deploy drain that holds now; zero when none does (DP-18).
	deployDrainUntil time.Time
	drains           drainClock
	// verified is the head each task's last verify ended on, verifyFails the failed runs on it, verifyOut that run's outcome.
	verified    map[model.TaskID]string
	verifyFails map[model.TaskID]verifyFails
	verifyOut   map[model.TaskID]VerifyOutcome
	// learnSkips is the learn skips logged on learnSkipDay, by project, cause and reason (SCENARIOS LR-25).
	learnSkipDay string
	learnSkips   map[string]bool
	// learnNoted is the end of the breaker each project was last told about.
	learnNoted map[string]time.Time
	// verifyWaits is the project of each task whose verify found the project's verify lock held (SCENARIOS VF-51).
	verifyWaits map[model.TaskID]string
	// saved is the loop state of each task as last written to the store (SCENARIOS SP-18).
	saved map[model.TaskID]store.LoopState
	// releaseReading marks a project whose release PR read runs off the loop (MG-31).
	releaseReading map[string]bool
	bots           botHoldState // the auto-merges of bot PRs held by a ci or release hold (MG-38)
	// ownRed is each run whose reported red is being compared with its merge base (BR-18).
	ownRed map[model.RunID]ownRedReport
	// reserveGaps is each run whose reported red waits for the read of its branch's gap (CH-117).
	reserveGaps map[model.RunID]model.Result
	// fixUnknown marks the fix tasks already warned about as neither live nor archived (BR-19).
	fixUnknown map[model.TaskID]bool
	// outageReading marks a task whose forge outage status poll runs off the loop (SCENARIOS GH-56).
	outageReading map[model.TaskID]bool
	// ciRerunning marks a task whose stopped CI runs are being started again off the loop (SCENARIOS GH-123).
	ciRerunning map[model.TaskID]bool
	// baseReading marks a project whose base watch reads off the loop, baseUnread one whose last watch read failed.
	baseReading map[string]bool
	baseUnread  map[string]bool
	// autoRefused marks a question fanin must not answer on its own; it is not offered again (OA-25).
	autoRefused map[string]bool
	done        chan func(context.Context)
	reapScans   int         // SW-7
	reaper      reaperState // the pass in flight and the removals it retries (SCENARIOS SW-25 to SW-29)
	temp        tempState   // the run temp directories still to remove (SCENARIOS SW-22, SW-23)
	// wipBusy marks projects with a wip pass in flight, wipUnknown the logged branches of no task (SW-21).
	wipBusy    map[string]bool
	wipUnknown map[string]bool
	// reapCursor is the id of the last failed resource the reaper tried again (SCENARIOS SW-8).
	reapCursor int64
	// Timers owns the stall, liveness and fix-wait state (spec: docs/dev/spec/sched.md, Components).
	Timers
	// Reconciler owns the reconcile pass, the restart and the lease state (spec: docs/dev/spec/sched.md, Components).
	Reconciler
	// Admission owns the dispatch, the slots and the parked PRs (spec: docs/dev/spec/sched.md, Components).
	Admission
	// applied counts the runtime events and stream ends the loop handled; background the goroutines goCounted runs.
	applied, background atomic.Int64
	// backgroundEnded, set by tests before Run, runs each time background drops; it must not block.
	backgroundEnded func()
	// refused counts the leases refused in drain; drainStart and drainStop are nil once seen (SCENARIOS RP-16).
	refused    atomic.Int64
	drainStart <-chan struct{}
	drainStop  <-chan struct{}
	// drainUntil is when a stop cuts what is still in flight; zero until a stop (SCENARIOS RP-17, RP-18).
	drainUntil time.Time
	// views and starts are the task reads kept while the store commits no write (SCENARIOS SQ-52).
	views  map[string]viewAt
	starts startsAt
	// hostOwes are the handovers and nudges that wait for their host, by run (RH-31).
	hostOwes map[model.RunID]hostOwed
	quota    quotaHolds // the runs the model's usage limit holds (SCENARIOS GH-65 to GH-67)
}

// New returns a scheduler of the projects with loop: fanin; each must run on fanind's own host.
func New(d Deps) (*Scheduler, error) {
	s := &Scheduler{d: d, watched: map[model.RunID]*watch{}, spawning: map[model.RunID]context.CancelFunc{}, closing: map[model.RunID]bool{}, salvaging: map[model.TaskID]bool{}, salvageTries: map[model.TaskID]int{}, changed: map[prKey]prFiles{},
		stopped: map[string]bool{}, done: make(chan func(context.Context)), drainStart: d.Drain.Started(), drainStop: d.Drain.Stopping(),
		gates: map[model.TaskID]gate.State{}, netDown: map[model.TaskID]netOutage{},
		hygieneDown: map[model.TaskID]netOutage{}, treeWaits: map[model.TaskID]bool{},
		agentDown: map[model.TaskID]netOutage{}, busy: map[model.TaskID]turnState{},
		held: map[model.TaskID]mergeJob{}, slotWaits: map[model.TaskID]*slotWait{}, drainHeld: map[model.TaskID]*slotWait{},
		heads: newHeadState(), scopeChecked: map[model.TaskID]bool{}, scopeOwed: map[model.TaskID]bool{}, stuckReads: map[model.TaskID]bool{},
		verified: map[model.TaskID]string{}, verifyFails: map[model.TaskID]verifyFails{}, verifyOut: map[model.TaskID]VerifyOutcome{}, verifyWaits: map[model.TaskID]string{},
		descReview: map[model.TaskID]string{}, accepting: map[model.TaskID]string{}, catchingUp: map[model.TaskID]bool{}, asides: map[model.TaskID]uint64{}, saved: map[model.TaskID]store.LoopState{},
		releaseReading: map[string]bool{}, ownRed: map[model.RunID]ownRedReport{},
		reserveGaps:   map[model.RunID]model.Result{},
		fixUnknown:    map[model.TaskID]bool{},
		outageReading: map[model.TaskID]bool{}, ciRerunning: map[model.TaskID]bool{}, baseReading: map[string]bool{},
		baseUnread: map[string]bool{}, autoRefused: map[string]bool{},
		cursors: map[string]int64{}, savedCursors: map[string]int64{}, errHold: map[string]time.Time{}, hostOwes: map[model.RunID]hostOwed{}, reaper: newReaperState()}
	s.quota, s.d.Quota = newQuotaHolds(), orBackoff(d.Quota)
	s.MergeQueue, s.GateControl, s.Timers = newMergeQueue(&s.d, s), newGateControl(&s.d, s), newTimers(&s.d, s)
	s.Reconciler, s.Admission = newReconciler(&s.d, s), newAdmission(&s.d, s)
	if err := checkMergeDeps(d); err != nil {
		return nil, err
	}
	if s.d.Placer == nil {
		s.d.Placer = spread{s: s}
	}
	s.d.fillOptional()
	if w, ok := s.d.Placer.(watched); ok {
		w.picks = s.picksOn
		s.d.Placer = w
	}
	for _, p := range d.Config.Projects {
		if p.Loop != config.LoopFanin {
			continue
		}
		if err := d.checkHost(d.Config, p); err != nil {
			return nil, err
		}
		s.projects = append(s.projects, p)
	}
	if err := checkRequiredDeps(s.d, s.projects); err != nil {
		return nil, err
	}
	return s, nil
}

// Projects names the projects the scheduler drives.
func (s *Scheduler) Projects() []string {
	out := make([]string, 0, len(s.projects))
	for _, p := range s.projects {
		out = append(out, p.Name)
	}
	return out
}

// Run resumes every live run, then reacts until ctx ends; a stop by ctx is no failure of any task.
func (s *Scheduler) Run(ctx context.Context) error {
	if err := s.startPhases(ctx); err != nil {
		return err
	}
	stopped, err := s.d.Store.Stopped(ctx)
	if err != nil {
		return fmt.Errorf("sched: restore the paused projects: %w", err)
	}
	for _, p := range stopped {
		s.stopped[p] = true
	}
	if err := s.dropStaleLeases(ctx); err != nil {
		return err
	}
	if err := s.resume(ctx); err != nil {
		return err
	}
	if err := s.resumeReviews(ctx); err != nil {
		return err
	}
	if err := s.resumeSentBacks(ctx); err != nil {
		return err
	}
	for _, p := range s.projects {
		if err := s.armHolds(ctx, p.Name); err != nil {
			return err
		}
		if err := s.armBaseWatch(ctx, p.Name); err != nil {
			return err
		}
	}
	s.askAllStuck(ctx)
	// A stop wins over any work picked alongside it: no step runs on a cancelled ctx.
	for ctx.Err() == nil {
		changed, drainChanged := s.d.Store.Changed(), s.armDrainStart()
		s.timedStep(ctx)
		if err := s.flushLoop(ctx); err != nil {
			s.fail(ctx, err)
		}
		if s.drained(ctx) {
			s.unwatchAll()
			return nil
		}
		wake, err := s.nextWake(ctx)
		if err != nil {
			s.fail(ctx, err)
			wake = s.d.Clock.At(s.retryAt)
		}
		s.observeGates()
		s.signalIdle()
		var posted func(context.Context)
		select {
		case <-ctx.Done():
		case <-changed:
		case <-wake:
		case <-drainChanged:
		case <-s.drainStart:
		case <-s.drainStop:
		case <-s.d.HostChanged:
		case <-s.d.Reap.C():
			s.askReap()
		case posted = <-s.done:
		}
		s.takePosts(ctx, posted)
		if ctx.Err() == nil && s.drainAsked() {
			s.stopAndDrain(ctx)
		}
	}
	s.unwatchAll()
	return nil
}
