package sched

import (
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// Timers is the per-run timers (stall, worker timeout, footer wait), the nudges, the stalled-project and liveness
// alarms and the fix waiters (spec: docs/dev/spec/sched.md, Components; SCENARIOS WD, AW). It owns the alarm state
// below and calls the rest of fanind through host.
type Timers struct {
	d    *Deps
	host timerHost
	// stalled marks each project raised as stalled until it recovers; stallWake is when the next one may be due.
	stalled    map[string]bool
	stallCause map[string]askedCause // newest asked stalled question and its cause, per project
	stallWake  time.Time
	deadlocked map[string]bool // projects whose WD-14 alarm was counted
	// fixBlocked holds, per project, the lane tasks whose WD-27 question was raised.
	fixBlocked map[string]map[model.TaskID]model.FixBlockReason
}

// timerHost is what Timers calls outside itself: runs, leases, store transitions, gates, notes and the loop state
// it reads.
type timerHost interface {
	hostWait(ctx context.Context, p config.Project, t model.Task) (model.HostWait, bool, error)
	startsHeld() bool
	activity(ctx context.Context, run model.Run) (time.Time, error)
	afterScan(ctx context.Context, p config.Project, h runtime.RunHandle, ev runtime.RunEvent,
		sc scan) error
	busyReason(ctx context.Context, id model.TaskID, run model.Run) (string, error)
	closeSaving(ctx context.Context, p config.Project, run model.Run)
	deferNudge(ctx context.Context, p config.Project, run model.Run, name prompt.Name,
		send func(context.Context) error) (bool, error)
	endsWithPR(p config.Project, task model.Task) bool
	errHeld(project string) bool
	fail(ctx context.Context, err error)
	fireGate(ctx context.Context, p config.Project, t store.Timer, task model.Task,
		runs []model.Run) error
	fireHeadRetry(ctx context.Context, p config.Project, t store.Timer, task model.Task,
		runs []model.Run) error
	firerOf(kind string) func(context.Context, config.Project, store.Timer) error
	fixDepths(ctx context.Context, ready []model.Task, fixes map[model.TaskID]bool,
		holders []model.TaskID) (map[model.TaskID]int, error)
	goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context))
	handOver(ctx context.Context, p config.Project, run model.Run, reason string,
		why model.RolloverReason, fallback model.TaskState) error
	holdProject(ctx context.Context, project string, log *slog.Logger, err error)
	holdRun(ctx context.Context, p config.Project, run model.Run, tail string, until time.Time) error
	holdsOnQuota(w *watch, ev runtime.RunEvent) bool
	laneHolders(ctx context.Context, p config.Project, fixes map[model.TaskID]bool,
		except model.TaskID) ([]model.TaskID, error)
	liveRun(ctx context.Context, task model.TaskID, id model.RunID) (model.Run, bool, error)
	loadOf(ctx context.Context, p config.Project, v projectView) (load, error)
	markRedPRs(ctx context.Context, open []model.OpenPR, v projectView) error
	noteFixLane(ctx context.Context, p config.Project, in model.LivenessInput) error
	note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note)
	nudgeGone(ctx context.Context, p config.Project, run model.Run, cause error, text string) bool
	nudgeLost(ctx context.Context, p config.Project, run model.Run, cause error)
	openPRsOf(ctx context.Context, p config.Project, v projectView) ([]model.OpenPR, error)
	paneGone(id model.RunID) bool
	payBudgets(ctx context.Context) error
	post(ctx context.Context, fn func(context.Context)) bool
	project(name string) (config.Project, bool)
	quotaHeldTimer(ctx context.Context, p config.Project, t store.Timer, run model.Run) (bool, error)
	quotaPlanned(project string) bool
	quotaStop(ctx context.Context, p config.Project, w *watch, ev runtime.RunEvent) error
	quotaUntil() (time.Time, bool)
	wallCredit(ctx context.Context, run model.Run) (time.Duration, bool, error)
	raiseFixBlocks(ctx context.Context, p config.Project, v model.Liveness) error
	recordQueueWaits(ctx context.Context, p config.Project, in model.LivenessInput,
		v model.Liveness) error
	stallTreeOf(ctx context.Context, p config.Project, run model.Run) (stallTree, error)
	takeStored(ctx context.Context, p config.Project, run model.Run) (bool, error)
	treeIntact(ctx context.Context, t stallTree) error
	unwatch(id model.RunID)
	view(ctx context.Context, p config.Project) (projectView, error)
	waitsOnOwner(ctx context.Context, run model.Run, act time.Time) (bool, error)
	watchGated(ctx context.Context, p config.Project) error
	logFor(project string, task model.TaskID, run model.RunID) *slog.Logger
	watchOf(id model.RunID) *watch
	projectList() []config.Project
	paused(project string) bool
	isPicking(id model.TaskID) bool
}

func newTimers(d *Deps, host timerHost) Timers {
	return Timers{d: d, host: host, stalled: map[string]bool{}, stallCause: map[string]askedCause{},
		deadlocked: map[string]bool{}, fixBlocked: map[string]map[model.TaskID]model.FixBlockReason{}}
}

// logFor is the scheduler's logger of a project, task and run.
func (s *Timers) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.host.logFor(project, task, run)
}

// wakeStallBy moves the next stall pass forward to due at the latest.
func (s *Timers) wakeStallBy(due time.Time) { s.stallWake = earliest(s.stallWake, due) }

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
