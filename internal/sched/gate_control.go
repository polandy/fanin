package sched

import (
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// GateControl is the gate turn, the review and the PR-shape follow-ups of a gated task (spec: docs/dev/spec/sched.md,
// Components; SCENARIOS GH). It owns the gate and review state below and calls the rest of fanind through host.
type GateControl struct {
	d    *Deps
	host gateHost
	// headReads counts the failed reads of each task's reported PR head (SCENARIOS GH-28).
	headReads map[model.TaskID]int
	// expected is the head on origin each task's next head read must show (SCENARIOS GH-100, AW-65).
	expected map[model.TaskID]expectedHead
	// filesReads counts the failed changed-files reads of each gating task (SCENARIOS GH-29).
	filesReads map[model.TaskID]int
	// reviewed is the head each task's last review posted on, reviewFails the failed runs on it, nudgedReview the last review nudge of a run.
	reviewed     map[model.TaskID]string
	reviewFails  map[model.TaskID]reviewFails
	nudgedReview map[model.RunID]reviewNudged
	// decided is the head whose decisions fanind read last for a task, and found none missing or sent back.
	decided   map[model.TaskID]string
	deciding  map[model.TaskID]decidingRead
	decideSeq uint64
	fresh     freshState // OC-63 to OC-65: the fresh reviews of an unchanged head
	// reviewDrain is the lease token of each task's cancelled review whose late result has not come back (GH-47).
	reviewDrain map[model.TaskID]string
	// ciReading marks a ci hold whose base read runs off the loop, ciUnread one whose last read failed.
	ciReading, ciUnread map[string]bool
	// sharedReds is the red cause each PR task was last gated red on, for the shared-red hold (SCENARIOS FX-3).
	sharedReds map[model.TaskID]sharedSeen
	// covers is what each task's gated question asked about, in memory only: a restart forgets it (MG-43).
	covers map[model.TaskID]goCover
}

// gateHost is what GateControl calls outside itself: leases, store transitions, runs, merges, notes and the loop
// state it reads.
type gateHost interface {
	acceptedReview(ctx context.Context, p config.Project, run model.Run, pr int,
		res gate.Result) (done bool, err error)
	activeCIHold(ctx context.Context, project string, task model.TaskID) (model.Hold, bool, error)
	agentOutage(ctx context.Context, p config.Project, run model.Run, head string,
		cause error) (due time.Time, detail string)
	agentOutages() map[model.TaskID]netOutage
	adoptHead(ctx context.Context, p config.Project, run model.Run, task model.Task, head string) error
	alsoReview(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) string
	arbitrate(ctx context.Context, p config.Project, run model.Run, call arbiterCall) error
	askCurrent(ctx context.Context, p config.Project, run model.Run, pr int, head string,
		ask func(context.Context) error) error
	askForeignHead(ctx context.Context, p config.Project, run model.Run, pr int, head, why string) error
	askOwner(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, detail string) error
	endGo(ctx context.Context, p config.Project, run model.Run, head string, why goEnd) error
	askOwnerErr(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, err error, detail string) error
	askOwnerWith(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, build detailTx) error
	awaitSlot(ctx context.Context, p config.Project, run model.Run) (bool, error)
	approvedOther(ctx context.Context, id model.TaskID, head string) (bool, error)
	baseFailLog(ctx context.Context, p config.Project, sha string) (digest.Digest, error)
	bindReady(id model.TaskID, head string)
	bindAsked(id model.TaskID, head string)
	blockAnalysis(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, why string) error
	blocked(ctx context.Context, p config.Project, task model.Task, run model.Run,
		res model.Result) error
	breakOrDiagnose(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
		why string) (handled bool, err error)
	catchingUpOn(id model.TaskID) bool
	catchUpThenReview(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
		head string) error
	clashHold(ctx context.Context, p config.Project, task model.Task, run model.Run, pr int,
		release func(model.Run) error) error
	clashRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error
	closeAnalysis(ctx context.Context, p config.Project, run model.Run, detail string) error
	closedPR(ctx context.Context, p config.Project, run model.Run, pr int, why string) error
	cutMerge(ctx context.Context, p config.Project, run model.Run, pr int) (*mergeJob, error)
	committed(ctx context.Context, p config.Project, task model.Task, run model.Run,
		res model.Result) error
	gateLeftScope(ctx context.Context, p config.Project, run model.Run) (bool, error)
	deferForge(ctx context.Context, p config.Project, run model.Run, ref string,
		err error) (bool, error)
	disputed(ctx context.Context, run model.Run, l []model.Blocker) (bool, error)
	effortOpts(ctx context.Context, p config.Project, run model.Run) ([]nudgeOpt, error)
	endLease(ctx context.Context, l store.Lease) bool
	fail(ctx context.Context, err error)
	failLog(ctx context.Context, p config.Project, run model.Run, pr int) failText
	failWith(ctx context.Context, log *slog.Logger, err error)
	flagOffTopicNothing(ctx context.Context, p config.Project, task model.Task, run model.Run,
		reason string) error
	forgeOutage(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error
	freshReviewTurn(ctx context.Context, p config.Project, run model.Run, pr int, head,
		paused string) (handled bool, err error)
	gateTurn(ctx context.Context, p config.Project, run model.Run, pr int) error
	goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context))
	gone(ctx context.Context, id model.TaskID) bool
	handOver(ctx context.Context, p config.Project, run model.Run, reason string,
		why model.RolloverReason, fallback model.TaskState) error
	coldWake(ctx context.Context, p config.Project, run model.Run) (bool, error)
	coldHandover(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
		failures bool, count func(*model.Budget), also func(ctx context.Context, tx *store.Tx) error) error
	verifySettling(id model.TaskID, res gate.Result) bool
	awaitVerifyStatus(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error
	hasLease(ctx context.Context, id model.TaskID, kind model.LeaseKind) (bool, error)
	headClaim(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
		head string) (why string, foreign bool, err error)
	headReport(ctx context.Context, p config.Project, run model.Run) (model.Run, error)
	hygieneHead(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
		head forge.PR) error
	liftBecause(ctx context.Context, p config.Project, h model.Hold, why string) (bool, error)
	liftGreen(ctx context.Context, p config.Project, h model.Hold, head forge.BranchHead) (bool, error)
	liftIfGreen(ctx context.Context, p config.Project, h model.Hold) (lifted bool, readErr, err error)
	logRead(id model.TaskID, pr int) error
	memory(ctx context.Context, p config.Project) string
	mockupGate(ctx context.Context, p config.Project, task model.Task, run model.Run, pr int) (bool, error)
	note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note)
	noteQuality(ctx context.Context, id model.TaskID, res gate.Result) error
	nothingReported(ctx context.Context, p config.Project, run model.Run, text string) error
	nudgeWith(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
		failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error
	openBlockers(ctx context.Context, p config.Project, run model.Run, pr int) string
	openPushed(ctx context.Context, p config.Project, task model.Task, run model.Run,
		res model.Result) error
	opensBranch(p config.Project) bool
	parkKeeping(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, build detailTx) error
	parkOnHold(ctx context.Context, p config.Project, run model.Run, pr int,
		res gate.Result) (bool, error)
	parkRedOnReserve(ctx context.Context, p config.Project, run model.Run) (bool, error)
	pauseReview(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, detail string) error
	post(ctx context.Context, fn func(context.Context)) bool
	project(name string) (config.Project, bool)
	pushedReport(ctx context.Context, p config.Project, task model.Task, run model.Run) error
	quotaDefersAgent(ctx context.Context, p config.Project, id model.TaskID) (bool, error)
	quotaLimited(ctx context.Context, project string, id model.TaskID, runID model.RunID,
		notice string) (time.Time, error)
	scopeBlocked(ctx context.Context, p config.Project, task model.Task, run model.Run,
		res model.Result) (bool, error)
	rateHeld(ctx context.Context, p config.Project, run model.Run, kind string) (bool, error)
	// startRateHold holds the account's forge calls until reset plus the margin.
	startRateHold(ctx context.Context, p config.Project, run model.Run, reset time.Time) error
	// rateHoldEnd is when the account's hold lifts; zero without one.
	rateHoldEnd(p config.Project) time.Time
	ready(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error
	rearm(ctx context.Context, t store.Timer, due time.Time,
		extra func(context.Context, *store.Tx) error) error
	redCauses(ctx context.Context, p config.Project) []prompt.Lesson
	redKey(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) string
	redOrPark(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
		files []string, filesErr error) error
	redVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
		res gate.Result) error
	repeatRed(ctx context.Context, p config.Project, run model.Run, pr int,
		res gate.Result) (repeated, parked bool, err error)
	reportPushOf(ctx context.Context, p config.Project, run model.Run) (reportPush, error)
	retryCarried(ctx context.Context, p config.Project, task model.Task, runs []model.Run) bool
	reviewHint(ctx context.Context, p config.Project, run model.Run, pr int, head, why string) string
	reviewTreeFree(project string) func(context.Context) time.Time
	reviewResultPath(run model.Run, head string) string
	scopeOrGate(ctx context.Context, p config.Project, run model.Run, task model.Task, pr int,
		head forge.PR) error
	renewCIFix(ctx context.Context, p config.Project, h model.Hold, ended bool) (out renewal, readErr, err error)
	setCIHold(ctx context.Context, p config.Project, red []string, head forge.BranchHead,
		fix model.TaskID, d digest.Digest) (model.TaskID, error)
	sharedRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error
	startGate(ctx context.Context, p config.Project, run model.Run, pr int, head *forge.PR) error
	startMerge(ctx context.Context, p config.Project, id model.TaskID, regate bool) error
	takeLatePR(ctx context.Context, p config.Project, task model.Task, run model.Run,
		ev model.Event) (bool, error)
	takeLeaseAt(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
		subject, result string, expired func(context.Context) error) (store.Lease, context.Context, error)
	toOwner(ctx context.Context, p config.Project, run model.Run, state model.TaskState,
		cause model.StopCause, detail string) error
	transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error
	treeFor(ctx context.Context, p config.Project, task model.Task, hint string) (worktree.Tree, bool, error)
	triageRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
		why string) (handled bool, note string, err error)
	gatedText(id model.TaskID) string
	unmovedReport(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR) (handled bool, err error)
	verdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error
	verifyHint(p config.Project, id model.TaskID, res gate.Result, why string) string
	writeReviewResult(ctx context.Context, p config.Project, path string, run model.Run, pr int, out ReviewOutcome)
	logFor(project string, task model.TaskID, run model.RunID) *slog.Logger
	busyTurns() map[model.TaskID]turnState
	descReviews() map[model.TaskID]string
	drainHeldWaits() map[model.TaskID]*slotWait
	gateStates() map[model.TaskID]gate.State
	goAgains() map[model.TaskID]bool
	gatedHead(id model.TaskID) string
	heldMerges() map[model.TaskID]mergeJob
	hygieneOutages() map[model.TaskID]netOutage
	inflightLeases() map[string]leased
	slotWaiting() map[model.TaskID]*slotWait
	view(ctx context.Context, p config.Project) (projectView, error)
	settleGo(ctx context.Context, p config.Project, run model.Run, res gate.Result, next func(context.Context) error) error
	standingGo(id model.TaskID, head string) bool
	stopsCI(p config.Project, run model.Run, pr int, res gate.Result) nudgeOpt
	stuckReading() map[model.TaskID]bool
	wakeStallBy(due time.Time)
}

func newGateControl(d *Deps, host gateHost) GateControl {
	return GateControl{d: d, host: host, headReads: map[model.TaskID]int{}, expected: map[model.TaskID]expectedHead{}, filesReads: map[model.TaskID]int{},
		reviewed: map[model.TaskID]string{}, reviewFails: map[model.TaskID]reviewFails{},
		nudgedReview: map[model.RunID]reviewNudged{},
		decided:      map[model.TaskID]string{}, deciding: map[model.TaskID]decidingRead{},
		fresh: freshState{read: map[model.TaskID]int64{}, hold: map[model.TaskID]bool{},
			until: map[model.TaskID]time.Time{}, again: map[model.TaskID]bool{}},
		reviewDrain: map[model.TaskID]string{}, ciReading: map[string]bool{},
		ciUnread: map[string]bool{}, sharedReds: map[model.TaskID]sharedSeen{}, covers: map[model.TaskID]goCover{}}
}

// logFor is the scheduler's logger of a project, task and run.
func (s *GateControl) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.host.logFor(project, task, run)
}

// reviewFailsOf is the failed review runs on the task's reviewed head.
func (s *GateControl) reviewFailsOf(id model.TaskID) reviewFails { return s.reviewFails[id] }

// freshHeld says a queued task is held from a worker while its fresh review runs (SCENARIOS OC-64).
func (s *GateControl) freshHeld(id model.TaskID) bool {
	if end, ok := s.fresh.until[id]; ok && !s.d.Clock.Now().Before(end) {
		delete(s.fresh.until, id)
		delete(s.fresh.hold, id)
	}
	return s.fresh.hold[id]
}
