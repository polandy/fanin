package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// The reaper's limits.
const (
	// ReapPerPass bounds the removals one reconcile pass tries across all projects, so a backlog never stalls the loop.
	ReapPerPass = 16
	// RunDirRetain is how long a done or canceled task keeps its run directories.
	RunDirRetain = 7 * 24 * time.Hour
	// branchSep joins a checkout and a branch in a local_branch locator; git refuses it in a branch name.
	branchSep = ":"
)

// ErrBadLocator is an open resource the reaper cannot read; it stays open with the error (SCENARIOS SW-8).
var ErrBadLocator = errors.New("sched: bad resource locator")

// ReapTrees are the removals the reaper asks of Worktrees; *worktree.Maker is the real one.
type ReapTrees interface {
	// Remove removes the clean, pushed worktree at path; one gone is nil, a dirty one ErrDirty (SCENARIOS SW-6, SW-9).
	Remove(ctx context.Context, p config.Project, path string) error
	// RemoveDetached force-removes the detached review worktree at path; one gone is nil (SCENARIOS SW-6).
	RemoveDetached(ctx context.Context, p config.Project, path string) error
	// DeleteBranch deletes the pushed local branch; one gone is nil (SCENARIOS SW-6).
	DeleteBranch(ctx context.Context, p config.Project, branch string) error
}

// BranchLocator is the locator of the local branch in the checkout at path.
func BranchLocator(path, branch string) string {
	return path + branchSep + branch
}

// register records each resource launch creates before any of them exists; an error creates none (SCENARIOS SW-10).
func (s *Scheduler) register(ctx context.Context, p config.Project, run model.Run, spec runtime.RunSpec) error {
	rs := []model.Resource{{Kind: model.ResourceRunDir, Locator: s.d.Files.RunDir(run.ID)}}
	if spec.Branch != "" {
		rs = append(rs, model.Resource{Kind: model.ResourceWorktree, Locator: spec.Worktree},
			model.Resource{Kind: model.ResourceLocalBranch, Locator: BranchLocator(p.Path, spec.Branch)})
	}
	rs = append(rs, model.Resource{Kind: model.ResourcePane, Locator: spec.Agent})
	for _, r := range rs {
		r.Project, r.TaskID, r.RunID = p.Name, run.TaskID, run.ID
		if err := s.d.Store.RegisterResource(ctx, r); err != nil {
			return fmt.Errorf("sched: register the %s %s before creating it: %w", r.Kind, r.Locator, err)
		}
	}
	return nil
}

// reapTask is what the reaper needs about the task of a resource.
type reapTask struct {
	task model.Task
	runs map[model.RunID]model.Run
	last model.RunID
}

// reapItem is one due resource and the task it belongs to; p is on the host the resource is on.
type reapItem struct {
	p  config.Project
	r  model.Resource
	rt reapTask
}

// reap removes the open resources of finished tasks and ended runs and releases them; a failure is kept on the
// resource and tried again next pass, never an error of the pass (SCENARIOS SW-6 to SW-9, SW-11). A resource on a host
// that is not up, or lost within the pass, is marked unreachable and takes no try (SCENARIOS RH-27).
func (s *Scheduler) reap(ctx context.Context) {
	var due []reapItem
	for _, p := range s.projects {
		log := s.d.Log.With("project", p.Name)
		open, err := s.d.Store.OpenResources(ctx, p.Name)
		if err != nil {
			log.ErrorContext(ctx, "sched: reaper: read the open resources", "err", err)
			continue
		}
		tasks := map[model.TaskID]reapTask{}
		for _, r := range open {
			s.reapScans++
			if it, ok := s.reapItemOf(ctx, p, r, tasks); ok {
				due = append(due, it)
			}
		}
	}
	slices.SortStableFunc(due, s.reapOrder)
	s.reapItems(ctx, due)
	s.sweepTrees(ctx)
	s.sweepWip(ctx)
	s.cleanTemp(ctx)
}

// reapItems removes the due resources in order until ReapPerPass were tried; every one on a host that is down is marked.
func (s *Scheduler) reapItems(ctx context.Context, due []reapItem) {
	tries, lost := 0, map[string]bool{}
	for _, it := range due {
		if _, down := s.d.hostDown(it.p.Host); down || lost[it.p.Host] {
			s.reapUnreachable(ctx, it)
			continue
		}
		if tries == ReapPerPass {
			continue
		}
		err := s.remove(ctx, it.p, it.r, it.rt.runs[it.r.RunID])
		if errors.Is(err, sshexec.ErrHostUnreachable) {
			lost[it.p.Host] = true
			s.reapUnreachable(ctx, it)
			continue
		}
		tries++
		s.reapTried(ctx, it, err)
	}
}

// reapTried records the outcome of a removal the host answered: the resource is released, or kept with err.
func (s *Scheduler) reapTried(ctx context.Context, it reapItem, err error) {
	if !untried(it.r) {
		s.reapCursor = it.r.ID
	}
	if err != nil {
		s.reapFailed(ctx, it.p, it.r, err)
		return
	}
	delete(s.reapWas, it.r.ID)
	if err := s.d.Store.ReleaseResource(ctx, it.r.ID); err != nil {
		s.logFor(it.p.Name, it.r.TaskID, it.r.RunID).ErrorContext(ctx, "sched: reaper: release",
			"kind", it.r.Kind, "locator", it.r.Locator, "err", err)
	}
}

// reapItemOf is open resource r of p with its task when it is due; one whose task cannot be read is kept, as are the
// worktree and branch of a task whose work is not saved yet (SCENARIOS SP-42).
func (s *Scheduler) reapItemOf(ctx context.Context, p config.Project, r model.Resource,
	tasks map[model.TaskID]reapTask) (reapItem, bool) {
	if r.Kind == model.ResourcePane && s.closing[r.RunID] {
		return reapItem{}, false
	}
	rt, err := s.reapTaskOf(ctx, tasks, r.TaskID)
	if errors.Is(err, store.ErrNotFound) {
		s.reapFailed(ctx, p, r, err)
		return reapItem{}, false
	}
	if err != nil {
		// No last_error: it would say the reaper tried r, and so end a salvage its task still owes.
		s.logFor(p.Name, r.TaskID, r.RunID).ErrorContext(ctx, "sched: reaper: read the task", "err", err)
		return reapItem{}, false
	}
	if !s.reapDue(r, rt) {
		return reapItem{}, false
	}
	if r.Kind == model.ResourceWorktree || r.Kind == model.ResourceLocalBranch {
		held, err := s.salvageHeld(ctx, p, rt.task)
		if err != nil {
			s.logFor(p.Name, r.TaskID, r.RunID).ErrorContext(ctx, "sched: reaper: read the salvage", "err", err)
		}
		if err != nil || held {
			return reapItem{}, false
		}
	}
	host, err := resourceHost(p, r, rt)
	if err != nil {
		s.reapFailed(ctx, p, r, err)
		return reapItem{}, false
	}
	return reapItem{p: onHost(p, host), r: r, rt: rt}, true
}

// resourceHost is the host r is on: a worktree and its branch are on the task's, a run directory and a pane on their
// run's, which outlives the task's (LD-14), and a review worktree is always here. A run that cannot be told in a
// project with a worker host is ErrBadLocator, never a guess.
func resourceHost(p config.Project, r model.Resource, rt reapTask) (string, error) {
	switch r.Kind {
	case model.ResourceReviewWorktree:
		return config.HostLocal, nil
	case model.ResourceRunDir, model.ResourcePane:
	default:
		return OnTaskHost(p, rt.task).Host, nil
	}
	run, ok := rt.runs[r.RunID]
	if !ok && len(p.RemoteHosts()) > 0 {
		return "", fmt.Errorf("%w: %s %s names run %q, which task %s does not have; its host is unknown, delete it by hand",
			ErrBadLocator, r.Kind, r.Locator, r.RunID, r.TaskID)
	}
	if run.Worker.Host == "" && run.Worker.Pane == "" {
		// A run from before runs.host was written at its creation.
		return cmp.Or(rt.task.Host, config.HostLocal), nil
	}
	return cmp.Or(run.Worker.Host, config.HostLocal), nil
}

// untried reports whether the reaper never tried r: a host that is not up takes no try (SCENARIOS RH-27).
func untried(r model.Resource) bool {
	return r.LastError == "" || r.LastError == model.ResourceUnreachable
}

// salvageHeld reports whether the work of task is being saved or still has to be; the store decides, the mark of a
// running salvage only saves its reads (SCENARIOS SP-42).
func (s *Scheduler) salvageHeld(ctx context.Context, p config.Project, task model.Task) (bool, error) {
	if s.salvaging[task.ID] {
		return true, nil
	}
	_, owed, err := s.salvageOwed(ctx, p, task)
	return owed, err
}

// reapOrder puts resources never tried first, by kind; then the failed ones by id, starting after the last one tried,
// so failing rows rotate and never starve the rest of the budget (SCENARIOS SW-8).
func (s *Scheduler) reapOrder(a, b reapItem) int {
	if c := boolCompare(!untried(a.r), !untried(b.r)); c != 0 {
		return c
	}
	if untried(a.r) {
		return slices.Index(model.AllResourceKinds, a.r.Kind) - slices.Index(model.AllResourceKinds, b.r.Kind)
	}
	if c := boolCompare(a.r.ID <= s.reapCursor, b.r.ID <= s.reapCursor); c != 0 {
		return c
	}
	return cmp.Compare(a.r.ID, b.r.ID)
}

// boolCompare orders false before true.
func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

func (s *Scheduler) reapTaskOf(ctx context.Context, tasks map[model.TaskID]reapTask, id model.TaskID) (reapTask, error) {
	if rt, ok := tasks[id]; ok {
		return rt, nil
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return reapTask{}, fmt.Errorf("sched: reaper: read task %q: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return reapTask{}, fmt.Errorf("sched: reaper: read the runs of %s: %w", id, err)
	}
	rt := reapTask{task: task, runs: map[model.RunID]model.Run{}}
	for _, run := range runs {
		rt.runs[run.ID] = run
		rt.last = run.ID
	}
	tasks[id] = rt
	return rt, nil
}

// reapDue says whether r goes: every kind of a done or canceled task, the run directories a week later; the pane and
// review worktree of a failed task or of an ended run that is not the task's latest. A failed task keeps its
// worktree, branch and logs, since a requeue may need them.
func (s *Scheduler) reapDue(r model.Resource, rt reapTask) bool {
	runScoped := r.Kind == model.ResourcePane || r.Kind == model.ResourceReviewWorktree
	switch rt.task.State {
	case model.TaskDone, model.TaskCanceled:
		return r.Kind != model.ResourceRunDir || !s.d.Clock.Now().Before(rt.task.UpdatedAt.Add(RunDirRetain))
	case model.TaskFailed:
		return runScoped
	}
	run, ok := rt.runs[r.RunID]
	return runScoped && ok && run.State.Terminal() && run.ID != rt.last
}

// removeTree is the one removal of a worktree, a review worktree or a local branch; one gone already is nil.
func removeTree(ctx context.Context, wt ReapTrees, p config.Project, kind model.ResourceKind, locator string) error {
	switch kind {
	case model.ResourceWorktree:
		return wt.Remove(ctx, p, locator)
	case model.ResourceReviewWorktree:
		return wt.RemoveDetached(ctx, p, locator)
	case model.ResourceLocalBranch:
		path, branch, ok := strings.Cut(locator, branchSep)
		if !ok || path != p.Path {
			return fmt.Errorf("%w: local branch locator %q is not %s%s<branch>", ErrBadLocator, locator, p.Path,
				branchSep)
		}
		return wt.DeleteBranch(ctx, p, branch)
	}
	return fmt.Errorf("%w: %s %s is no worktree or branch", ErrBadLocator, kind, locator)
}

// remove deletes r; one gone already is nil.
func (s *Scheduler) remove(ctx context.Context, p config.Project, r model.Resource, run model.Run) error {
	wt := s.d.Worktrees
	if wt == nil && r.Kind != model.ResourceRunDir && r.Kind != model.ResourcePane {
		return fmt.Errorf("%w: %s %s of project %s; wire Deps.Worktrees", ErrNoWorktrees, r.Kind, r.Locator, p.Name)
	}
	switch r.Kind {
	case model.ResourceWorktree, model.ResourceReviewWorktree, model.ResourceLocalBranch:
		return removeTree(ctx, wt, p, r.Kind, r.Locator)
	case model.ResourceRunDir:
		if isRemote(p) {
			if err := s.d.Files.RemoveRemoteRunDir(ctx, p, r.RunID); err != nil {
				return err
			}
		}
		return s.d.Files.RemoveRunDir(r.Locator)
	case model.ResourcePane:
		if run.Worker.Pane == "" {
			return nil
		}
		if err := s.d.Runtime.Stop(ctx, handle(p.Name, run)); err != nil {
			return err
		}
		return s.d.Files.Closed(run.ID)
	}
	return fmt.Errorf("%w: resource %d has kind %q", ErrBadLocator, r.ID, r.Kind)
}

// reapUnreachable marks the resource of it unreachable, once per outage and without an event: nothing is known about it
// (SCENARIOS RH-27).
func (s *Scheduler) reapUnreachable(ctx context.Context, it reapItem) {
	if it.r.LastError == model.ResourceUnreachable {
		return
	}
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.MarkResource(ctx, it.r.ID, model.ResourceUnreachable)
		return err
	}); err != nil {
		s.logFor(it.p.Name, it.r.TaskID, it.r.RunID).ErrorContext(ctx, "sched: reaper: record the unreachable host",
			"host", it.p.Host, "kind", it.r.Kind, "locator", it.r.Locator, "err", err)
		return
	}
	if s.reapWas == nil {
		s.reapWas = map[int64]string{}
	}
	s.reapWas[it.r.ID] = it.r.LastError
	s.logFor(it.p.Name, it.r.TaskID, it.r.RunID).InfoContext(ctx, "sched: reaper waits for the host", "host", it.p.Host,
		"kind", it.r.Kind, "locator", it.r.Locator)
}

// reapFailed keeps r open with the failure; a dirty worktree or an undeletable leftover is reported once as resource_kept (SCENARIOS SW-8, SW-9, SW-17).
func (s *Scheduler) reapFailed(ctx context.Context, p config.Project, r model.Resource, cause error) {
	log := s.logFor(p.Name, r.TaskID, r.RunID)
	msg := cause.Error()
	if errors.Is(cause, worktree.ErrDirty) {
		msg = model.ResourceDirty
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		prev, err := tx.MarkResource(ctx, r.ID, msg)
		if prev == model.ResourceUnreachable {
			prev = s.reapWas[r.ID]
		}
		leftover := errors.Is(cause, worktree.ErrLeftover)
		if err != nil || prev == msg || (msg != model.ResourceDirty && !leftover) {
			return err
		}
		detail := fmt.Sprintf("%s %s has uncommitted files; commit or clean them, the reaper removes it next pass",
			r.Kind, r.Locator)
		if leftover {
			detail = fmt.Sprintf("%s %s stays: %v", r.Kind, r.Locator, cause)
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventResourceKept, Project: p.Name, TaskID: r.TaskID,
			RunID: r.RunID, Detail: detail})
		return err
	})
	log.WarnContext(ctx, "sched: reaper kept a resource", "kind", r.Kind, "locator", r.Locator, "err", cause)
	if err != nil {
		log.ErrorContext(ctx, "sched: reaper: record the failure", "kind", r.Kind, "locator", r.Locator, "err", err)
	}
}
