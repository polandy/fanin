package sched

import (
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// Admission is the dispatch: the slots, the fix lane, the pileup of open PRs and the parked ones, the dispatch holds
// and the spawn of a picked task (spec: docs/dev/spec/sched.md, Components; SCENARIOS SP, PK, CH, FX). It owns the
// state below and calls the rest of fanind through host.
type Admission struct {
	d    *Deps
	host admissionHost
	// picking holds the slot of each task whose picker or planner runs.
	picking map[model.TaskID]reservation
	// passed holds the tasks the running fill picked and could not start; the fill picks none of them again (OC-72).
	passed map[model.TaskID]bool
	// gaps are the reserve gap scans (CH-74).
	gaps gapState
	// violated holds the keys of each project's standing invariant violations, noted once (FX-5, FX-6).
	violated map[string]map[string]bool
	// endedSlots are the slots of each project's ended tasks, kept while the store commits no write (SQ-52).
	endedSlots map[string]slotsAt
	// turn counts the ready tasks fill started; a limit ends a fill early, so projects take a host's slots by turn.
	turn fillTurn
	// live are the runs of every project that hold an endpoint session, kept while the store commits no write (LD-34).
	live liveRunsAt
}

// fillTurn is how many ready tasks fill started and may start; a zero limit is no limit. first is the task the
// project offered, which its fill tries before its pick order.
type fillTurn struct {
	limit, started int
	first          model.TaskID
}

// admissionHost is what Admission calls outside itself: the project view, the quota plan, the spawn's worktree and
// launch, the leases and the loop state it reads.
type admissionHost interface {
	appendFixEvent(ctx context.Context, p config.Project, id model.TaskID, typ model.EventType, detail string,
		attrs model.Attrs) error
	backingOff(ctx context.Context, project string) (map[model.TaskID]bool, error)
	beforeSpawn(id model.TaskID)
	beginPlan(ctx context.Context, p config.Project, task model.Task, slot int) error
	branchWait(ctx context.Context, p config.Project, t model.Task) (bool, error)
	checkInvariants(ctx context.Context, p config.Project) (bool, error)
	checkLiveness(ctx context.Context) error
	closeSuperseded(ctx context.Context, p config.Project, runs []model.Run)
	continueFresh(ctx context.Context, p config.Project, task model.Task) (continued, error)
	drainHolds(ctx context.Context, p config.Project, run model.Run) (bool, error)
	end(ctx context.Context, task model.Task, detail string, failed bool)
	endLease(ctx context.Context, l store.Lease) bool
	errHeld(project string) bool
	fail(ctx context.Context, err error)
	fallbackOf(id model.TaskID, kind string) (string, *config.QuotaCandidate)
	fillFirst(ctx context.Context, p config.Project) error
	fillGapped(ctx context.Context, p config.Project) error
	fillPausedLane(ctx context.Context, p config.Project) error
	goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context))
	holdProject(ctx context.Context, project string, log *slog.Logger, err error)
	inflightLeases() map[string]leased
	launch(ctx context.Context, p config.Project, task model.Task, run model.Run, spec runtime.RunSpec)
	logFor(project string, task model.TaskID, run model.RunID) *slog.Logger
	modelFor(p config.Project, task model.Task, picked string, fb *config.QuotaCandidate) (config.ModelChoice, error)
	overlapping(ctx context.Context, p config.Project, ready []model.Task, open []model.OpenPR,
		fixes map[model.TaskID]bool) map[model.TaskID]bool
	ownerAnswers(ctx context.Context, id model.TaskID) ([]string, error)
	ownerNotes(ctx context.Context, id model.TaskID) ([]string, error)
	parkRunaway(ctx context.Context, p config.Project, run model.Run, lead string) error
	post(ctx context.Context, fn func(context.Context)) bool
	promptExtras(ctx context.Context, p config.Project, vars *prompt.Vars) error
	quotaGate(ctx context.Context, p config.Project, task model.Task) (bool, error)
	quotaSkips(id model.TaskID) bool
	quotaUntil() (time.Time, bool)
	recordUsage(ctx context.Context, p config.Project, id model.TaskID, phase model.Phase, what, mdl string,
		u headless.Usage) error
	reserveParked(ctx context.Context, p config.Project, t model.Task, o *model.OpenPR) error
	reservedFiles(ctx context.Context, p config.Project, pr int) ([]string, bool)
	runaway(ctx context.Context, id model.TaskID) (string, bool, error)
	takeLease(ctx context.Context, p config.Project, id model.TaskID, kind model.LeaseKind, subject string,
		expired func(context.Context) error) (store.Lease, context.Context, error)
	taskMemory(ctx context.Context, p config.Project, task model.Task) string
	taskPR(ctx context.Context, t model.Task) (int, error)
	taskRedCauses(ctx context.Context, p config.Project, task model.Task) []prompt.Lesson
	treeFor(ctx context.Context, p config.Project, task model.Task, hint string) (worktree.Tree, bool, error)
	view(ctx context.Context, p config.Project) (projectView, error)
	dropFallback(id model.TaskID)
	freshHeld(id model.TaskID) bool
	gateStates() map[model.TaskID]gate.State
	paused(project string) bool
	projectList() []config.Project
	slotWaiting() map[model.TaskID]*slotWait
	startNows(ctx context.Context) (map[model.TaskID]bool, error)
	stoppedProjects() map[string]bool
	undrivenFlagged(id model.TaskID) bool
}

func newAdmission(d *Deps, host admissionHost) Admission {
	return Admission{d: d, host: host, picking: map[model.TaskID]reservation{},
		passed: map[model.TaskID]bool{}, violated: map[string]map[string]bool{}, endedSlots: map[string]slotsAt{}}
}

// logFor is the scheduler's logger of a project, task and run.
func (s *Admission) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.host.logFor(project, task, run)
}
