package sched

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/safego"
)

// ReapRetryMax is the longest pause before the reaper tries a failing removal again; the pause starts at
// ReconcileEvery and doubles (SCENARIOS SW-27).
const ReapRetryMax = time.Hour

// activityReap names the reaper's removal in the log of a drain that cut it.
const activityReap = "reap"

// reaperState is what the loop knows about the reaper: the pass that runs and the failures it retries later.
type reaperState struct {
	// busy marks a pass in flight; began is its start, which every pause of the pass counts from.
	busy  bool
	began time.Time
	// asked has the next pass try the paused removals too (SCENARIOS SW-28).
	asked bool
	// cancel cuts the command in flight.
	cancel context.CancelFunc
	// tries counts the removals of the pass a host answered, lost are the hosts it lost (SCENARIOS RH-27).
	tries int
	lost  map[string]bool
	claim *reapClaim
	// rows, trees and wips are the failed removals by resource id, sweep directory and forge branch.
	rows  map[int64]reapRetry
	trees map[string]reapRetry
	wips  map[string]reapRetry
}

func newReaperState() reaperState {
	return reaperState{lost: map[string]bool{}, rows: map[int64]reapRetry{}, trees: map[string]reapRetry{},
		wips: map[string]reapRetry{}}
}

// reapRetry is one failing removal: its last failure, the host it was on, the pause it reached and when it is due.
type reapRetry struct {
	cause string
	host  string
	pause time.Duration
	at    time.Time
}

// again is r after one more failure in the pass that began then.
func (r reapRetry) again(began time.Time, host, cause string) reapRetry {
	pause := min(max(2*r.pause, ReconcileEvery), ReapRetryMax)
	return reapRetry{cause: cause, host: host, pause: pause, at: began.Add(pause)}
}

// waits says whether r is not due yet at now.
func (r reapRetry) waits(now time.Time) bool { return now.Before(r.at) }

// dueNow makes every failed removal of m due.
func dueNow[K comparable](m map[K]reapRetry) {
	for k, r := range m {
		r.at = time.Time{}
		m[k] = r
	}
}

// reapClaim is the one removal in flight; a start that needs what it removes waits in then, a review for done, as every
// review of one PR uses the same worktree path (SCENARIOS SW-26).
type reapClaim struct {
	project  string
	kind     model.ResourceKind
	done     chan struct{}
	tasks    []model.TaskID
	locators []string
	then     []func(context.Context)
}

// blocks says whether the start of spec for task must wait for the removal.
func (c *reapClaim) blocks(p config.Project, task model.TaskID, spec runtime.RunSpec) bool {
	return c != nil && (slices.Contains(c.tasks, task) || slices.Contains(c.locators, spec.Worktree) ||
		slices.Contains(c.locators, BranchLocator(p.Path, spec.Branch)))
}

// reap starts one pass over the open resources of finished tasks and ended runs, then the sweeps, unless one still
// runs or fanind stops. The loop picks what is due and records each outcome; every command runs off it, one at a time
// (SCENARIOS SW-6 to SW-9, SW-11, SW-25, SW-29).
func (s *Scheduler) reap(ctx context.Context) {
	if s.reaper.busy || s.stopping() {
		return
	}
	if s.reaper.asked {
		s.reaper.asked = false
		dueNow(s.reaper.rows)
		dueNow(s.reaper.trees)
		dueNow(s.reaper.wips)
	}
	s.reaper.busy, s.reaper.began, s.reaper.tries = true, s.d.Clock.Now(), 0
	clear(s.reaper.lost)
	due := s.reapScan(ctx)
	slices.SortStableFunc(due, s.reapOrder)
	s.reapNext(ctx, due)
}

// reapScan lists the due resources of every project and forgets the failures of released ones.
func (s *Scheduler) reapScan(ctx context.Context) []reapItem {
	var due []reapItem
	failed := s.reaper.rows
	kept := map[int64]reapRetry{}
	read := true
	for _, p := range s.projects {
		open, err := s.d.Store.OpenResources(ctx, p.Name)
		if err != nil {
			s.d.Log.With("project", p.Name).ErrorContext(ctx, "sched: reaper: read the open resources", "err", err)
			read = false
			continue
		}
		tasks := map[model.TaskID]reapTask{}
		for _, r := range open {
			s.reapScans++
			if it, ok := s.reapItemOf(ctx, p, r, tasks); ok {
				due = append(due, it)
			}
			if f, ok := failed[r.ID]; ok {
				kept[r.ID] = f
			}
		}
	}
	if read {
		s.reaper.rows = kept
	}
	return due
}

// reapNext starts the next removal of due, until ReapPerPass were tried; then the sweeps follow. Every resource on a
// host that is down is marked.
func (s *Scheduler) reapNext(ctx context.Context, due []reapItem) {
	for i, it := range due {
		if s.stopping() {
			break
		}
		_, down := s.d.hostDown(it.p.Host)
		down = down || s.reaper.lost[it.p.Host]
		if down && it.r.LastError == model.ResourceUnreachable || !down && s.reaper.tries == ReapPerPass {
			continue
		}
		it, ok := s.reapAgain(ctx, it)
		if !ok {
			continue
		}
		if down {
			s.reapUnreachable(ctx, it)
			continue
		}
		s.reapStart(ctx, it, due[i+1:])
		return
	}
	s.sweepTrees(ctx)
}

// reapAgain reads the resource of it and its task again right before the removal; ok is false when it was released, or
// is not due any more because its task started again or its config changed (SCENARIOS SW-26).
func (s *Scheduler) reapAgain(ctx context.Context, it reapItem) (reapItem, bool) {
	p, ok := s.project(it.p.Name)
	if !ok {
		return it, false
	}
	open, err := s.d.Store.OpenResources(ctx, p.Name)
	if err != nil {
		s.logFor(p.Name, it.r.TaskID, it.r.RunID).ErrorContext(ctx, "sched: reaper: read the resource again", "err", err)
		return it, false
	}
	i := slices.IndexFunc(open, func(r model.Resource) bool { return r.ID == it.r.ID })
	if i < 0 {
		return it, false
	}
	return s.reapItemOf(ctx, p, open[i], map[model.TaskID]reapTask{})
}

// reapStart removes the resource of it off the loop, records the outcome on it and goes on with rest.
func (s *Scheduler) reapStart(ctx context.Context, it reapItem, rest []reapItem) {
	run := it.rt.runs[it.r.RunID]
	pane := it.r.Kind == model.ResourcePane
	if pane {
		s.closing[it.r.RunID] = true
	}
	claim := &reapClaim{project: it.p.Name, kind: it.r.Kind, tasks: []model.TaskID{it.r.TaskID}, locators: []string{it.r.Locator}}
	s.removeOff(ctx, claim, func(ctx context.Context) error { return s.remove(ctx, it.p, it.r, run) },
		func(ctx context.Context, err error) {
			if pane {
				delete(s.closing, it.r.RunID)
				if err == nil && run.Worker.Pane != "" {
					err = s.d.Files.Closed(run.ID)
				}
			}
			s.reapAnswered(ctx, it, err)
		},
		func(ctx context.Context) { s.reapNext(ctx, rest) })
}

// removeOff runs remove off the loop under claim, then on the loop: answered with its error, the starts that waited
// for claim, and next.
func (s *Scheduler) removeOff(ctx context.Context, claim *reapClaim, remove func(context.Context) error,
	answered func(context.Context, error), next func(context.Context)) {
	rctx, cancel := context.WithCancel(ctx)
	claim.done = make(chan struct{})
	s.reaper.claim, s.reaper.cancel = claim, cancel
	s.goCounted(ctx, s.d.Log, func(ctx context.Context) {
		defer cancel()
		err := safego.Call(rctx, remove)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			answered(ctx, err)
			s.reaper.claim = nil
			close(claim.done)
			for _, start := range claim.then {
				start(ctx)
			}
			next(ctx)
		})
	})
}

// reapAnswered records the end of a removal: the host is lost, or the resource was tried.
func (s *Scheduler) reapAnswered(ctx context.Context, it reapItem, err error) {
	if errors.Is(err, sshexec.ErrHostUnreachable) {
		s.reaper.lost[it.p.Host] = true
		s.reapUnreachable(ctx, it)
		return
	}
	s.reaper.tries++
	s.reapTried(ctx, it, err)
}

// reapPassed ends the pass and starts the sweeps that run beside the loop on their own; a pass asked for meanwhile
// follows at the next step.
func (s *Scheduler) reapPassed(ctx context.Context) {
	s.reaper.busy = false
	if s.stopping() {
		return
	}
	s.sweepWip(ctx)
	s.cleanTemp(ctx)
	if s.reaper.asked {
		s.reconcileAt = time.Time{}
	}
}

// askReap has the next step run a reconcile pass whose reaper also tries what it had put off (SCENARIOS SW-16, SW-28).
func (s *Scheduler) askReap() {
	s.reaper.asked = true
	s.reconcileAt = time.Time{}
}

// waitsForReaper has a start that needs what the reaper is removing run again once that removal is recorded, unless the
// task moved on by then (SCENARIOS SW-26).
func (s *Scheduler) waitsForReaper(p config.Project, task model.Task, run model.Run, spec runtime.RunSpec) bool {
	claim := s.reaper.claim
	if !claim.blocks(p, task.ID, spec) {
		return false
	}
	claim.then = append(claim.then, func(ctx context.Context) { s.launchAfterReap(ctx, p, task, run, spec) })
	return true
}

// launchAfterReap launches run when it is still about to start; an unreadable run fails the start.
func (s *Scheduler) launchAfterReap(ctx context.Context, p config.Project, task model.Task, run model.Run,
	spec runtime.RunSpec) {
	now, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	if now.State != model.RunStarting {
		s.logFor(p.Name, task.ID, run.ID).InfoContext(ctx, "sched: start dropped; the run ended while it waited for the reaper",
			"state", now.State)
		return
	}
	s.launch(ctx, p, task, run, spec)
}

// reviewTreeFree answers a wait, called off the loop, until the reaper no longer removes a review worktree of project;
// it returns the time the review may begin (SCENARIOS SW-26).
func (s *Scheduler) reviewTreeFree(project string) func(context.Context) time.Time {
	c := s.reaper.claim
	if c == nil || c.project != project || c.kind != model.ResourceReviewWorktree {
		return func(context.Context) time.Time { return s.d.Clock.Now() }
	}
	return func(ctx context.Context) time.Time {
		select {
		case <-c.done:
		case <-ctx.Done():
		}
		return s.d.Clock.Now()
	}
}

// reviewing says whether a review of task, or of one that replaced it directly or through others, is in flight: it may
// be about to use the path of an earlier review of the same PR. Replacements that cannot be read count as reviewed.
func (s *Scheduler) reviewing(ctx context.Context, task model.Task) bool {
	reviewed := map[model.TaskID]bool{}
	for _, a := range s.inflight {
		if a.lease.Kind == model.LeaseReview {
			reviewed[a.lease.TaskID] = true
		}
	}
	if len(reviewed) == 0 {
		return false
	}
	found := false
	_, err := model.ResolveAfter(task.ID, func(id model.TaskID) (model.Task, error) {
		found = found || reviewed[id]
		return s.d.Store.Task(ctx, id)
	})
	if err != nil && !found {
		s.logFor(task.Project, task.ID, "").ErrorContext(ctx, "sched: reaper: read the replacements of the task", "err", err)
	}
	return found || err != nil
}
