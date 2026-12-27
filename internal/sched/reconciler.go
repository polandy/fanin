package sched

import (
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// Reconciler is the reconcile pass, the restart and resume, the stuck questions and the activity leases (spec:
// docs/dev/spec/sched.md, Components; SCENARIOS RP, WD-8, WD-9, WD-11, WD-30). It owns the state below and calls
// the rest of fanind through host.
type Reconciler struct {
	d    *Deps
	host reconcileHost
	// reconcileAt is when the next reconciliation pass runs (WD-8); zero runs it at the first step.
	reconcileAt time.Time
	// deferredSince is when the reconcile pass was first deferred for a busy loop; zero when it is not.
	deferredSince time.Time
	// inflight is each background activity this process runs under a store lease, by lease token (SCENARIOS WD-9).
	inflight map[string]leased
	// unreported is each activity whose lease expired but whose restart or report failed; the next pass retries it.
	unreported map[string]leased
	// cutReviews: the review leases with a result file a stop left; hookResults: those of merge leases (RP-21 to RP-25).
	cutReviews  []store.Lease
	hookResults map[model.TaskID]string
	// repairs counts the reconcile repairs per task and reason, quiet the last event the loop caused (WD-11).
	repairs map[model.TaskID][]store.Repair
	quiet   map[model.TaskID]int64
	// gateSince: each gate episode's start; driverless, undriven: the pass's driverless tasks (WD-30).
	gateSince  map[model.TaskID]time.Time
	undriven   undrivenState
	driverless int
	// prReading: the pass reads the PR; saving: tasks whose paused work is saved (stuck question waits).
	prReading, saving map[model.TaskID]bool
}

// reconcileHost is what Reconciler calls outside itself: the gate, merge and handover steps it resumes, the loop's
// state it reads and the store transitions.
type reconcileHost interface {
	adoptLate(ctx context.Context, p config.Project, t model.Task, runs []model.Run) error
	adoptReportedLate(ctx context.Context, p config.Project, t model.Task, runs []model.Run, open bool) (asked bool, err error)
	afterMerge(ctx context.Context, j mergeJob, fixFor, head string) mergeEnd
	askOwnerWith(ctx context.Context, p config.Project, run model.Run, cause model.StopCause, build detailTx) error
	beginMerge(ctx context.Context, j mergeJob) error
	evaluateLearn(ctx context.Context)
	fail(ctx context.Context, err error)
	gateTurn(ctx context.Context, p config.Project, run model.Run, pr int) error
	goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context))
	handOver(ctx context.Context, p config.Project, run model.Run, reason string, why model.RolloverReason,
		fallback model.TaskState) error
	heldStill(ctx context.Context, j mergeJob) error
	lateOfReport(ctx context.Context, run model.Run) (lateReport, error)
	liftOrphanOutages(ctx context.Context, pr progress) error
	logFor(project string, task model.TaskID, run model.RunID) *slog.Logger
	lose(w *watch)
	mergeDone(ctx context.Context, j mergeJob, detail string) error
	note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note)
	onStoreEvent(ctx context.Context, ev model.Event) error
	ownerGo(ctx context.Context, p config.Project, id model.TaskID, head string) error
	pollHeads(ctx context.Context, pr progress)
	post(ctx context.Context, fn func(context.Context)) bool
	project(name string) (config.Project, bool)
	reap(ctx context.Context)
	reapWorkers(ctx context.Context) error
	refuseInDrain(ctx context.Context, p config.Project, id model.TaskID, what, subject string) error
	restoreLoop(id model.TaskID, l store.LoopState) error
	resumeBlocked(ctx context.Context, p config.Project, t model.Task) error
	resumeSalvages(ctx context.Context) error
	sampleRows(ctx context.Context)
	stopping() bool
	waitDriver(t model.Task, runs []model.Run) model.DriverKind
	toOwner(ctx context.Context, p config.Project, run model.Run, state model.TaskState, cause model.StopCause,
		detail string) error
	transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error
	ungated(ctx context.Context, p config.Project, task model.Task, runs []model.Run) error
	watch(ctx context.Context, project string, run model.Run)
	busyTurns() map[model.TaskID]turnState
	catchingUpOn(id model.TaskID) bool
	headStepping(id model.TaskID) bool
	logAwaited(id model.TaskID) bool
	keepLogs(open map[model.TaskID]bool)
	cursorOf(project string) int64
	eventCursor() int64
	gateStates() map[model.TaskID]gate.State
	heldMerges() map[model.TaskID]mergeJob
	isPicking(id model.TaskID) bool
	awaitsHead(run model.Run) bool
	projectList() []config.Project
	retryPending() map[retryKey]uint64
	savedLoops() map[model.TaskID]store.LoopState
	watchOf(id model.RunID) *watch
	watchedRuns() map[model.RunID]*watch
	goAgains() map[model.TaskID]bool
	mergeErrs() map[model.TaskID]bool
	hasVerdictHead(id model.TaskID) bool
	reviewFailsOf(id model.TaskID) reviewFails
	freshHoldTimer(t model.Task, kind string) bool
}

func newReconciler(d *Deps, host reconcileHost) Reconciler {
	return Reconciler{d: d, host: host, inflight: map[string]leased{}, unreported: map[string]leased{},
		hookResults: map[model.TaskID]string{}, repairs: map[model.TaskID][]store.Repair{}, quiet: map[model.TaskID]int64{},
		gateSince: map[model.TaskID]time.Time{}, prReading: map[model.TaskID]bool{}, saving: map[model.TaskID]bool{}}
}

// logFor is the scheduler's logger of a project, task and run.
func (s *Reconciler) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.host.logFor(project, task, run)
}

// inflightLeases is the live map of the activities this process runs under a store lease (SCENARIOS WD-9).
func (s *Reconciler) inflightLeases() map[string]leased { return s.inflight }

// undrivenFlagged says the task has an open undriven episode (SCENARIOS WD-30).
func (s *Reconciler) undrivenFlagged(id model.TaskID) bool { return s.undriven.flagged[id] }
