package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// The scheduler errors.
var (
	// ErrStatusUnknown is logged for a live run whose worker cannot be observed; nothing else is started for it.
	ErrStatusUnknown = errors.New("sched: worker status unknown")
	// ErrWorkerKind is a task whose worker kind cannot run a worker.
	ErrWorkerKind = errors.New("sched: worker kind cannot run a worker")
	// ErrRemoteHost is a loop: fanin project on a remote host fanind has no runner and tunnel for.
	ErrRemoteHost = errors.New("sched: loop: fanin on a remote host that is not wired")
	// ErrNoWorktrees is a Claude run spawned without Deps.Worktrees; it fails closed (SCENARIOS SP-12).
	ErrNoWorktrees = errors.New("sched: no worktree maker")
	// ErrMissingDep is a required Deps field left nil; New names each one (SCENARIOS FP-21, FP-22).
	ErrMissingDep = errors.New("sched: missing dependency")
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
	// Temp keeps each run's temp directory; nil leaves every worker fanind's TMPDIR (SCENARIOS SP-39, SW-22).
	Temp  RunTemp
	Clock clock.Clock
	Log   *slog.Logger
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
	// WipBranches deletes the wip branch of an ended task on the forge; nil leaves them (SCENARIOS SW-21).
	WipBranches WipForge
	// Hook runs the post-merge hook in StateDir; both are needed with a Merger.
	Hook     PostMerge
	StateDir string
	// PreGo runs a project's pre_go_check before its PR is ready for the go; nil with a pre_go_check asks the owner.
	PreGo PreGoCheck
	// BaseCI reads the base branch's checks before a merge; nil skips the CI hold rule (SCENARIOS MG-8).
	BaseCI BaseCI
	// Outages reads the forge status and reruns runs an outage kept from starting; nil is a broken gate (GH-56).
	Outages ForgeOutages
	// CIRuns stops the CI of a head its review sent back and runs it again; nil stops none (GH-121).
	CIRuns CIRuns
	// Triage triages a repeat failure; nil keeps today's path (TR-1, TR-3).
	Triage Triager
	// CIFixes adopts an existing fix PR when a ci hold opens and sees one merged by others; nil does neither (MG-8).
	CIFixes CIFixes
	// Bots switches the auto-merge of bot PRs off for a ci or release hold; nil leaves them merging (SCENARIOS MG-38).
	Bots BotMerges
	// Quota is the daemon-wide quota backoff status reads, nil a fresh one (GH-66); Usage reads usage windows (QD-2).
	Quota *quota.Backoff
	Usage UsageReader
	// FailLog reads the failed CI step's log for the fix nudge; nil nudges with the check names alone (SCENARIOS GH-9).
	FailLog FailLogs
	// MainTests reads a suspect test's result on the base head before a fix task is queued; nil queues as before.
	MainTests MainTests
	// ReviewText reads the kept review text for the review nudge; nil nudges with the gate's reasons (SCENARIOS GH-10).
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
	// Decisions reads the missing decisions of a PR before its review starts (SCENARIOS AW-74); nil starts it at once.
	Decisions DecisionReader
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
	Owner Questions
	// BaseFeed pushes the mirror's base refs to a remote host's clone before each worktree prepare there; nil fails
	// every remote spawn (RH-8, RH-10).
	BaseFeed BaseFeed
	// RemoteHosts are the worker hosts fanind has a runner and a tunnel for since its start; a loop: fanin project on
	// another remote host is ErrRemoteHost.
	RemoteHosts map[string]bool
	// Hosts is the health of the remote worker hosts; nil holds every start on one (RH-31).
	Hosts HostHealth
	// Placer chooses the host of every start; nil is the spread: the task's kept host, else of the allowed hosts the one
	// with the lowest charged load, without a reading the one with the fewest live workers for its size (LD-1, LD-13).
	Placer Placer
	// HostCores is the number of cores of a host, false when nobody measured it; the spread weighs the live workers
	// of a host by it. Nil counts the workers plainly (LD-13).
	HostCores func(host string) (int, bool)
	// HostMirror is nil when the control host has the mirror of p that feeds host, else what is missing and how to make
	// it; the spread starts no new task on a host without one. Nil skips the check (LD-17).
	HostMirror func(p config.Project, host string) error
	// HostPlatform is the measured GOOS and GOARCH of a host, empty until its first reading; nil measures none (LD-15).
	HostPlatform func(host string) (os, arch string)
	// HostCheck is the last result of p's host_check on host; it is asked only for a project that has one. Nil is unknown
	// everywhere (LD-16).
	HostCheck func(p config.Project, host string) HostCheck
	// HostChanged wakes the loop when what HostCheck answers changed; nil never does.
	HostChanged <-chan struct{}
	// Loads judges the load of the host Placer chose, the spread included, and books the starts; nil reads no load (LD-9).
	Loads     LoadWatch
	Worktrees Worktrees    // prepares each Claude run's worktree before its start; nil fails every such spawn (SP-12)
	Skills    Provisioner  // provisions the skill of a verify-init run; nil fails such a spawn (VF-24)
	Legacy    LegacySkills // removes old in-worktree skill copies before each start; nil is off (VF-58)
	Installer Installer    // runs verify_run.maintain.setup before a maintain run; nil with a setup pauses it (VF-59)
	// Milestones moves the open milestones on before each dispatch; nil runs none (SCENARIOS MS-5 to MS-8).
	Milestones Milestones
	// ReloadWait bounds how long Reconfigure waits for the loop to take a config; zero is ReloadWait (CR-11).
	ReloadWait time.Duration
}

// checkHost refuses a project on a remote host fanind did not wire at its start.
func (d Deps) checkHost(cfg config.Config, p config.Project) error {
	names := p.HostNames()
	if len(names) == 0 {
		names = []string{p.Host}
	}
	for _, host := range names {
		if cfg.HostOf(config.Project{Host: host}).Local || d.RemoteHosts[host] {
			continue
		}
		return fmt.Errorf("%w: project %s on host %q; set the host's fanin_path, workdir and tunnel_port in hosts.yaml and "+
			"restart fanind", ErrRemoteHost, p.Name, host)
	}
	return nil
}
