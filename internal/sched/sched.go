// Package sched is fanind's event loop: it fills each project's slots with workers, watches them and ends the
// ones that stop answering (spec: docs/dev/spec/sched.md).
package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// The timer kinds the scheduler arms per task.
const (
	TimerStall   = "stall"
	TimerTimeout = "worker_timeout"
	// TimerAwait looks again at a worker that stopped while its background footer was live (SCENARIOS AW-11).
	TimerAwait = "await"
	// TimerCIHold re-reads the base branch of a ci hold; its task is the hold's fix task (SCENARIOS MG-8).
	TimerCIHold = "ci_hold"
	// TimerHeadRetry reads a PR head again after a transient forge error (SCENARIOS GH-28).
	TimerHeadRetry = "head_retry"
	// TimerBaseWatch reads the base head of a project for a red no merge has seen; it has no task (SCENARIOS MG-24).
	TimerBaseWatch = "base_watch"
	// TimerAutoResume queues a task whose worker could not be reached for a fresh run (SCENARIOS AW-50).
	TimerAutoResume = "auto_resume"
	// TimerSpawnRetry holds a queued task whose spawn met a network outage until its backoff ends (SCENARIOS SP-32).
	TimerSpawnRetry = "spawn_retry"
)

// EventBatch is how many store events one step reads at a time.
const EventBatch = 256

// RetryAfter is how long the loop waits before it retries a step that failed on a store read or write.
const RetryAfter = 30 * time.Second

// The scheduler errors.
var (
	// ErrStatusUnknown is logged for a live run whose worker cannot be observed; nothing else is started for it.
	ErrStatusUnknown = errors.New("sched: worker status unknown")
	// ErrWorkerKind is a task whose worker kind cannot run a worker.
	ErrWorkerKind = errors.New("sched: worker kind cannot run a worker")
	// ErrRemoteHost is a loop: fanin project on a remote host; fanind runs workers on its own host only.
	ErrRemoteHost = errors.New("sched: loop: fanin on a remote host")
	// ErrNoWorktrees is a Claude run spawned without Deps.Worktrees; it fails closed (SCENARIOS SP-12).
	ErrNoWorktrees = errors.New("sched: no worktree maker")
)

// Picker chooses a task for a non-owner task; *pick.Picker is the real one.
type Picker interface {
	Pick(ctx context.Context, req pick.Request) (pick.Result, error)
}

// Deps are the scheduler's collaborators.
type Deps struct {
	Config  config.Config
	Store   *store.Store
	Runtime runtime.WorkerRuntime
	Picker  Picker
	// Planner runs the plan run of a plan task; nil fails every plan task (SCENARIOS PL-2).
	Planner Planner
	Files   RunFiles
	Clock   clock.Clock
	Log     *slog.Logger
	// Unpushed lists a run's unpushed commits before NUDGE_SECURE (SCENARIOS AW-11, AW-12).
	Unpushed Unpushed
	// Busy reads the facts that show a silent worker is busy; nil reads none (SCENARIOS AW-33).
	Busy BusyProbe
	// Notify tells the owner about a blocked task; nil only logs the note.
	Notify notify.Notifier
	// Gates reads the gate of an analysis PR; nil leaves the PR unread for the owner's go.
	Gates PRGates
	// BeforeSpawn, when set, is called after a spawn read its task and before it writes the run: the sync point of
	// a test that races an edit against the spawn (SCENARIOS IN-9).
	BeforeSpawn func(id model.TaskID)
	// Waiting, when set, is called each time the loop is about to block.
	Waiting func()
	// Beat, when set, is called after each completed loop iteration and feeds the service manager's watchdog (WD-12).
	Beat func()
	// Stats, when set, receives the loop's stall numbers for /metrics (OB-11).
	Stats *metrics.Loop
	// Timings, when set, receives the loop's duration histograms and store row counts (SCENARIOS OB-31 to OB-36).
	Timings *metrics.Timings
	// Drain is fanind's drain switch; nil never drains (SCENARIOS RP-16).
	Drain *drain.State
	// Reap asks for a reaper pass at once (SCENARIOS SW-16); nil has none.
	Reap *ReapTrigger
	// Merger merges a gating task's PR on the owner's go; nil merges nothing.
	Merger Merger
	// Cleaner removes a merged PR's branches and worktree; nil leaves them (SCENARIOS MG-7).
	Cleaner Cleaner
	// Hook runs the post-merge hook in StateDir; both are needed with a Merger.
	Hook     PostMerge
	StateDir string
	// PreGo runs a project's pre_go_check before its PR is ready for the go; nil with a pre_go_check asks the owner.
	PreGo PreGoCheck
	// BaseCI reads the base branch's checks before a merge; nil skips the CI hold rule (SCENARIOS MG-8).
	BaseCI BaseCI
	// Outages reads the forge status and reruns runs an outage kept from starting; nil is a broken gate (GH-56).
	Outages ForgeOutages
	// Triage triages a repeat failure; nil keeps today's path (TR-1, TR-3).
	Triage Triager
	// CIFixes adopts an existing fix PR when a ci hold opens and sees one merged by others; nil does neither (MG-8).
	CIFixes CIFixes
	// Quota is the daemon-wide quota backoff status reads, nil a fresh one (GH-66); Usage reads usage windows (QD-2).
	Quota *quota.Backoff
	Usage UsageReader
	// FailLog reads the failed CI step's log for the fix nudge; nil nudges with the check names alone (SCENARIOS GH-9).
	FailLog FailLogs
	// MainTests reads a suspect test's result on the base head before a fix task is queued; nil queues as before.
	MainTests MainTests
	// ReviewText reads the review comment for the review nudge; nil nudges with the gate's reasons (SCENARIOS GH-10).
	ReviewText ReviewTexts
	// Branches saves a spent run's work and reads its branch for the handover; nil leaves both undone (AW-35, AW-36).
	Branches BranchWork
	// Opener opens the PR of a branch a Gitea worker pushed; nil leaves such a report blocked (SCENARIOS GT-1).
	Opener BranchOpener
	// PRs reads the task's PR for the handover; nil leaves the PR unread (SCENARIOS AW-35).
	PRs PRViews
	// OCDeliver and OCReview push and review a COMMITTED opencode branch; nil asks the owner (SCENARIOS OC-1, OC-6).
	OCDeliver OCDelivery
	OCReview  OCReviewer
	// Reviewer reviews a green PR head without fanin/review; nil leaves it to the worker's nudge (SCENARIOS OC-3, D5).
	Reviewer PRReviewer
	// Verifier runs the verify of a green-CI head without fanin/verify; nil leaves a required verify to the owner (SCENARIOS VF-10).
	Verifier PRVerifier
	Arbiter  Arbiter // rules on a stalled or disputed review; nil leaves it to the owner (SCENARIOS OC-31 to OC-37)
	// Scopes posts fanin/scope on each reported PR head before its gate; nil posts none (SCENARIOS SC-2).
	Scopes  ScopeChecks
	Clashes ClashChecks // reads what open PRs add, posts fanin/clash; nil is off (SCENARIOS CH-30)
	// BaseSync updates a branch whose head lacks the base instead of merging it; nil is off (SCENARIOS MG-29).
	BaseSync BaseSync
	// Hygiene fixes a bad PR title and merges a behind base before the scope check and gate; nil skips it (PH-1..4).
	Hygiene PRHygiene
	// Owner takes the workers' dialogs and pane answers; nil leaves a dialog to the timeout's spare (AW-9, WA-3).
	Owner     Questions
	Worktrees Worktrees    // prepares each Claude run's worktree before its start; nil fails every such spawn (SP-12)
	Skills    Provisioner  // provisions the skill of a verify-init run; nil fails such a spawn (VF-24)
	Legacy    LegacySkills // removes old in-worktree skill copies before each start; nil is off (VF-58)
	Installer Installer    // runs verify_run.maintain.setup before a maintain run; nil with a setup pauses it (VF-59)
	// Milestones moves the open milestones on before each dispatch; nil runs none (SCENARIOS MS-5 to MS-8).
	Milestones Milestones
	// ReloadWait bounds how long Reconfigure waits for the loop to take a config; zero is ReloadWait (CR-11).
	ReloadWait time.Duration
}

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
	// saving: tasks whose paused work is saved (stuck question waits); salvaging: cancelled work pushed (SP-36).
	saving, salvaging map[model.TaskID]bool
	budgets           budgetPass
	// picking holds the slot of each task whose picker or planner runs.
	picking map[model.TaskID]reservation
	// changed caches the changed files of each active PR, read off the loop (SCENARIOS CH-25, CH-41).
	changed map[prKey]prFiles
	// stopped are the projects a consumed pause holds until they are resumed.
	stopped map[string]bool
	// gapScans counts the reserve gap scans in flight per project; dispatch waits for them (SCENARIOS CH-74).
	gapScans map[string]int
	// gapSeen are the holders of each project's gapless series at its last gap scan or dispatch.
	gapSeen                map[string]map[string][]store.Reservation
	retryAt, deferredSince time.Time
	// reconcileAt and retentionAt are when the next reconciliation (WD-8) and telemetry retention (OB-17) pass run; zero runs it at the first step.
	reconcileAt, retentionAt time.Time
	// gates is the gate episode of each gating analysis task; busy marks a turn in flight.
	gates map[model.TaskID]gate.State
	// headReads counts the failed reads of each task's reported PR head (SCENARIOS GH-28).
	headReads map[model.TaskID]int
	// netDown tracks the spawn network outage of each task (SCENARIOS SP-32).
	netDown map[model.TaskID]netOutage
	// hygieneDown tracks the forge network outage a task's PR hygiene met (SCENARIOS PH-14).
	hygieneDown map[model.TaskID]netOutage
	// filesReads counts the failed changed-files reads of each gating task (SCENARIOS GH-29).
	filesReads map[model.TaskID]int
	busy       map[model.TaskID]turnState
	// slotWaits are the gate returns waiting for a slot (CH-10), drainHeld those a drain holds back (RP-42).
	slotWaits, drainHeld map[model.TaskID]*slotWait
	// held is a merge a hold paused and goAgain a standing go that the next green gate merges on.
	held    map[model.TaskID]mergeJob
	goAgain map[model.TaskID]bool
	// readyHead is the head of a task's last green verdict, the head its merge binds to (SCENARIOS MG-20); goHead
	// the head the owner's go was given for: only that head merges on the go (SCENARIOS MG-12).
	readyHead map[model.TaskID]string
	goHead    map[model.TaskID]string
	// mergeErr: the last merge attempt errored; prReading: the pass reads the PR; stuckReads: MG-16 reads the gate.
	mergeErr, prReading, stuckReads map[model.TaskID]bool
	heads                           headState
	// policyRefused is the head whose merge the base branch policy refused once; a second refusal of it asks the owner.
	policyRefused map[model.TaskID]string
	movedRounds   map[model.TaskID]int  // consecutive merges the forge refused for a moved head (MG-36)
	scopeChecked  map[model.TaskID]bool // tasks whose token scope was checked at gate start (MG-28)
	// inflight is each background activity this process runs under a store lease, by lease token (SCENARIOS WD-9).
	inflight map[string]leased
	// unreported is each activity whose lease expired but whose restart or report failed; the next pass retries it.
	unreported map[string]leased
	retries    retryState // pre-go and merge retries and their backoffs (MG-22, RP-27)
	// cutReviews: the review leases with a result file a stop left; hookResults: those of merge leases (RP-21 to RP-25).
	cutReviews  []store.Lease
	hookResults map[model.TaskID]string
	// reviewed is the head each task's last review posted on, reviewFails the failed runs on it, nudgedReview the last review nudge of a run.
	reviewed             map[model.TaskID]string
	reviewFails          map[model.TaskID]reviewFails
	nudgedReview         map[model.RunID]reviewNudged
	fresh                freshState              // OC-63 to OC-65: the fresh reviews of an unchanged head
	descReview, descOnly map[model.TaskID]string // OC-30: description fingerprint seen; set in descOnly when it alone blocks
	// accepting is the head whose owner-accepted fanin/review status is being posted, per task (SCENARIOS OC-50).
	accepting map[model.TaskID]string
	// catchingUp marks the tasks whose branch is being caught up with the base before its review (SCENARIOS OC-21).
	catchingUp map[model.TaskID]bool
	// reviewDrain is the lease token of each task's cancelled review whose late result has not come back (GH-47).
	reviewDrain map[model.TaskID]string
	// deployDrainUntil is the deadline of the deploy drain that holds now; zero when none does (DP-18).
	deployDrainUntil time.Time
	// verified is the head each task's last verify ended on, verifyFails the failed runs on it, verifyOut that run's outcome.
	verified    map[model.TaskID]string
	verifyFails map[model.TaskID]verifyFails
	verifyOut   map[model.TaskID]VerifyOutcome
	// verifyWaits is the project of each task whose verify found the project's verify lock held (SCENARIOS VF-51).
	verifyWaits map[model.TaskID]string
	// repairs counts the reconcile repairs per task and reason, quiet is the last event of each task the loop itself
	// caused in escalating (SCENARIOS WD-11).
	repairs map[model.TaskID][]store.Repair
	quiet   map[model.TaskID]int64
	// saved is the loop state of each task as last written to the store (SCENARIOS SP-18).
	saved map[model.TaskID]store.LoopState
	// ciReading marks a ci hold whose base read runs off the loop, ciUnread one whose last read failed, releaseReading
	// a project whose release PR read runs off the loop (MG-31).
	ciReading, ciUnread, releaseReading map[string]bool
	// sharedReds is the red cause each PR task was last gated red on, for the shared-red hold (SCENARIOS FX-3).
	sharedReds map[model.TaskID]sharedSeen
	// outageReading marks a task whose forge outage status poll runs off the loop (SCENARIOS GH-56).
	outageReading map[model.TaskID]bool
	// baseReading marks a project whose base watch reads off the loop, baseUnread one whose last watch read failed.
	baseReading map[string]bool
	baseUnread  map[string]bool
	// autoRefused marks a question fanin must not answer on its own; it is not offered again (OA-25).
	autoRefused map[string]bool
	done        chan func(context.Context)
	// gateSince: each gate episode's start; driverless, undriven: the pass's driverless tasks (WD-30); reapScans: SW-7.
	gateSince             map[model.TaskID]time.Time
	undriven              undrivenState
	driverless, reapScans int
	sweepErr              map[string]string
	// reapCursor is the id of the last failed resource the reaper tried again (SCENARIOS SW-8).
	reapCursor int64
	// stalled marks each project raised as stalled until it recovers; stallWake is when the next one may be due.
	stalled    map[string]bool
	stallCause map[string]askedCause // newest asked stalled question and its cause, per project
	stallWake  time.Time
	deadlocked map[string]bool // projects whose WD-14 alarm was counted
	// fixBlocked holds, per project, the lane tasks whose WD-27 question was raised.
	fixBlocked map[string]map[model.TaskID]model.FixBlockReason
	// applied counts the runtime events and stream ends the loop handled; background the goroutines goCounted runs.
	applied, background atomic.Int64
	// refused counts the leases refused in drain; drainStart and drainStop are nil once seen (SCENARIOS RP-16).
	refused    atomic.Int64
	drainStart <-chan struct{}
	drainStop  <-chan struct{}
	// drainUntil is when a stop cuts what is still in flight; zero until a stop (SCENARIOS RP-17, RP-18).
	drainUntil time.Time
	quota      quotaHolds // the runs the model's usage limit holds (SCENARIOS GH-65 to GH-67)
}

// New returns a scheduler of the projects with loop: fanin; each must run on fanind's own host.
func New(d Deps) (*Scheduler, error) {
	s := &Scheduler{d: d, watched: map[model.RunID]*watch{}, spawning: map[model.RunID]context.CancelFunc{}, closing: map[model.RunID]bool{}, saving: map[model.TaskID]bool{}, salvaging: map[model.TaskID]bool{}, picking: map[model.TaskID]reservation{}, changed: map[prKey]prFiles{},
		stopped: map[string]bool{}, gapScans: map[string]int{}, gapSeen: map[string]map[string][]store.Reservation{}, done: make(chan func(context.Context)), drainStart: d.Drain.Started(), drainStop: d.Drain.Stopping(),
		gates: map[model.TaskID]gate.State{}, headReads: map[model.TaskID]int{}, netDown: map[model.TaskID]netOutage{}, hygieneDown: map[model.TaskID]netOutage{}, filesReads: map[model.TaskID]int{}, busy: map[model.TaskID]turnState{},
		held: map[model.TaskID]mergeJob{}, goAgain: map[model.TaskID]bool{}, slotWaits: map[model.TaskID]*slotWait{}, drainHeld: map[model.TaskID]*slotWait{},
		readyHead: map[model.TaskID]string{}, goHead: map[model.TaskID]string{}, heads: newHeadState(), policyRefused: map[model.TaskID]string{}, movedRounds: map[model.TaskID]int{}, scopeChecked: map[model.TaskID]bool{}, mergeErr: map[model.TaskID]bool{}, prReading: map[model.TaskID]bool{}, stuckReads: map[model.TaskID]bool{},
		inflight: map[string]leased{}, unreported: map[string]leased{},
		hookResults: map[model.TaskID]string{}, reviewed: map[model.TaskID]string{},
		verified: map[model.TaskID]string{}, verifyFails: map[model.TaskID]verifyFails{}, verifyOut: map[model.TaskID]VerifyOutcome{}, verifyWaits: map[model.TaskID]string{},
		reviewFails: map[model.TaskID]reviewFails{}, nudgedReview: map[model.RunID]reviewNudged{}, fresh: freshState{read: map[model.TaskID]int64{}, hold: map[model.TaskID]bool{}}, descReview: map[model.TaskID]string{}, descOnly: map[model.TaskID]string{}, accepting: map[model.TaskID]string{}, catchingUp: map[model.TaskID]bool{}, reviewDrain: map[model.TaskID]string{}, saved: map[model.TaskID]store.LoopState{}, repairs: map[model.TaskID][]store.Repair{}, quiet: map[model.TaskID]int64{},
		ciReading: map[string]bool{}, sharedReds: map[model.TaskID]sharedSeen{}, ciUnread: map[string]bool{}, releaseReading: map[string]bool{}, outageReading: map[model.TaskID]bool{}, baseReading: map[string]bool{}, baseUnread: map[string]bool{}, autoRefused: map[string]bool{},
		cursors: map[string]int64{}, savedCursors: map[string]int64{}, errHold: map[string]time.Time{}, stalled: map[string]bool{}, stallCause: map[string]askedCause{}, deadlocked: map[string]bool{}, fixBlocked: map[string]map[model.TaskID]model.FixBlockReason{}, gateSince: map[model.TaskID]time.Time{}}
	s.quota, s.d.Quota = newQuotaHolds(), orBackoff(d.Quota)
	if err := checkMergeDeps(d); err != nil {
		return nil, err
	}
	if s.d.Notify == nil {
		s.d.Notify = notify.NewLog(d.Log)
	}
	for _, p := range d.Config.Projects {
		if p.Loop != config.LoopFanin {
			continue
		}
		if !d.Config.HostOf(p).Local {
			return nil, fmt.Errorf("%w: project %s runs on host %q; set loop: %s there until remote hosts are "+
				"scheduled", ErrRemoteHost, p.Name, p.Host, config.LoopBash)
		}
		s.projects = append(s.projects, p)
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
		changed, resumed := s.d.Store.Changed(), s.armDrainStart()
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
		draining := false
		select {
		case <-ctx.Done():
		case <-changed:
		case <-wake:
		case <-resumed:
		case <-s.drainStart:
			draining = true
		case <-s.drainStop:
			draining = true
		case <-s.d.Reap.C():
			s.reconcileAt = time.Time{}
		case posted = <-s.done:
		}
		if ctx.Err() == nil && draining {
			s.stopAndDrain(ctx)
		}
		if ctx.Err() == nil && posted != nil {
			s.timed(ctx, phasePosted, func() { posted(ctx) })
		}
	}
	s.unwatchAll()
	return nil
}
