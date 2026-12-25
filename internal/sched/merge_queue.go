package sched

import (
	"context"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// MergeQueue is the serial merge, the owner's go and the CI hold of a red base (spec: docs/dev/spec/sched.md,
// Components; SCENARIOS MG). It owns the merge state below and calls the rest of fanind through host.
type MergeQueue struct {
	d    *Deps
	host mergeHost
	// goAgain is a standing go that the next green gate merges on.
	goAgain map[model.TaskID]bool
	// readyHead is the head of a task's last green verdict, the head its merge binds to (SCENARIOS MG-20); goHead
	// the head the owner's go was given for: only that head merges on the go (SCENARIOS MG-12).
	readyHead map[model.TaskID]string
	goHead    map[model.TaskID]string
	// mergeErr: the last merge attempt errored.
	mergeErr map[model.TaskID]bool
	// policyRefused is the head whose merge the base branch policy refused once; a second refusal of it asks the owner.
	policyRefused map[model.TaskID]string
	movedRounds   map[model.TaskID]int // consecutive merges the forge refused for a moved head (MG-36)
	// syncs is each task's base sync that the forge accepted and whose new head is not judged yet (MG-37).
	syncs map[model.TaskID]ownSync
	// made is the base merge commits of each task fanind made, caughtUp the head it last updated before asking for the go (MG-43).
	made     map[model.TaskID][]string
	caughtUp map[model.TaskID]string
}

// mergeHost is what MergeQueue calls outside itself: leases, store transitions, the gate, runs, notes and the
// loop state it reads.
type mergeHost interface {
	admitFixLane(ctx context.Context, j mergeJob, h model.Hold) (admitted bool, end mergeEnd)
	askBlocked(ctx context.Context, p config.Project, run model.Run) error
	askOwner(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, detail string) error
	syncPending(ctx context.Context, j mergeJob, end mergeEnd) error
	awaitSlot(ctx context.Context, p config.Project, run model.Run) (bool, error)
	backToWork(ctx context.Context, p config.Project, run model.Run, detail string) error
	blockAnalysis(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, why string) error
	clashTell(ctx context.Context, p config.Project, notes []clashNote, force bool) error
	closeAnalysis(ctx context.Context, p config.Project, run model.Run, detail string) error
	closeGated(ctx context.Context, id model.TaskID) error
	conflictRun(ctx context.Context, j mergeJob, ownerDetail string) error
	endLease(ctx context.Context, l store.Lease) bool
	fail(ctx context.Context, err error)
	failRun(ctx context.Context, project string, run model.Run, err error)
	fixNothingRead(ctx context.Context, p config.Project, run model.Run, h model.Hold,
		text string) error
	flushLoop(ctx context.Context) error
	freezeOnGo(ctx context.Context, p config.Project, task model.Task) error
	draftEnd(ctx context.Context, j mergeJob) error
	gateTurn(ctx context.Context, p config.Project, run model.Run, pr int) error
	giveUpMerge(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, detail string) error
	goBackground(ctx context.Context, j mergeJob, res gate.Result) error
	goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context))
	gone(ctx context.Context, id model.TaskID) bool
	hasLease(ctx context.Context, id model.TaskID, kind model.LeaseKind) (bool, error)
	headMoved(ctx context.Context, j mergeJob, end mergeEnd) error
	inFlight(id model.TaskID, kind model.LeaseKind) bool
	learnFrom(ctx context.Context, j mergeJob)
	liftGreen(ctx context.Context, p config.Project, h model.Hold, head forge.BranchHead) (bool, error)
	markClosed(ctx context.Context, run model.Run, stopErr error) error
	mergeDropped(ctx context.Context, j mergeJob) (mergeEnd, bool)
	mergeExpired(ctx context.Context, j mergeJob) error
	mergeStoreError(ctx context.Context, j mergeJob, end mergeEnd) error
	mergedBefore(ctx context.Context, j mergeJob, fixFor string) (mergeEnd, bool)
	movedEnd(ctx context.Context, j mergeJob, head string) mergeEnd
	note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note)
	nudgeWith(ctx context.Context, p config.Project, run model.Run, name prompt.Name, v prompt.Vars,
		failLog logReader, count func(*model.Budget), opts ...nudgeOpt) error
	observeMerge(ctx context.Context, p string, run model.Run)
	openCIHold(ctx context.Context, p config.Project, log *slog.Logger, head forge.BranchHead,
		red []string) (lookErr, err error)
	openFixCandidates(ctx context.Context, project string) ([]model.Task, error)
	post(ctx context.Context, fn func(context.Context)) bool
	preGoExpired(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error
	preMerge(ctx context.Context, j mergeJob, head string) (mergeEnd, bool)
	readGate(ctx context.Context, j mergeJob) (gate.Result, error)
	readWaiting(ctx context.Context, p config.Project) error
	recordAgain(ctx context.Context, j mergeJob) mergeEnd
	redPR(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error
	refuseGo(ctx context.Context, p config.Project, id model.TaskID, head string, why goEnd) error
	retryDone(id model.TaskID, kind model.LeaseKind)
	reviewable(id model.TaskID, res gate.Result) bool
	syncMoved(ctx context.Context, j mergeJob) bool
	stickyRed(ctx context.Context, id model.TaskID, res gate.Result) (gate.Result, error)
	takeLease(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
		subject string, expired func(context.Context) error) (store.Lease, context.Context, error)
	takeLeaseAt(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind,
		subject, result string, expired func(context.Context) error) (store.Lease, context.Context, error)
	transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error
	unwatch(id model.RunID)
	verdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error
	verifiable(id model.TaskID, res gate.Result) bool
	waiting(id model.TaskID, kind model.LeaseKind) bool
	withDiffLines(ctx context.Context, j mergeJob) mergeJob
	logFor(project string, task model.TaskID, run model.RunID) *slog.Logger
	checkedHead(ctx context.Context, run model.Run) (string, error)
	gatedHead(id model.TaskID) string
	gateOutran(ctx context.Context, p config.Project, run model.Run, pr int, head string) error
	reviewedHead(id model.TaskID) string
	reviewOutran(id model.TaskID, reviewed string, res gate.Result) bool
	heldMerges() map[model.TaskID]mergeJob
	setClosing(id model.RunID, on bool)
}

func newMergeQueue(d *Deps, host mergeHost) MergeQueue {
	return MergeQueue{d: d, host: host, goAgain: map[model.TaskID]bool{}, readyHead: map[model.TaskID]string{},
		goHead: map[model.TaskID]string{}, mergeErr: map[model.TaskID]bool{}, policyRefused: map[model.TaskID]string{},
		movedRounds: map[model.TaskID]int{}, syncs: map[model.TaskID]ownSync{},
		made: map[model.TaskID][]string{}, caughtUp: map[model.TaskID]string{}}
}

// logFor is the scheduler's logger of a project, task and run.
func (s *MergeQueue) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.host.logFor(project, task, run)
}

// goAgains is the live map of the standing goes that the next green gate merges on.
func (s *MergeQueue) goAgains() map[model.TaskID]bool { return s.goAgain }

// mergeErrs is the live map of the tasks whose last merge attempt errored.
func (s *MergeQueue) mergeErrs() map[model.TaskID]bool { return s.mergeErr }

// readyHeads is the live map of the head of each task's last green verdict (SCENARIOS MG-20).
func (s *MergeQueue) readyHeads() map[model.TaskID]string { return s.readyHead }
