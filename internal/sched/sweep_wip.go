package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// WipForge reads and deletes branches on a project's forge; cmd/fanind's forges is the real one.
type WipForge interface {
	// WipHeads lists the project's wip/ branches on the forge; a failed read is an error, never "none".
	WipHeads(ctx context.Context, p config.Project) ([]string, error)
	// OpenHeads lists the head branches of the project's open PRs; a failed or cut-off read is an error.
	OpenHeads(ctx context.Context, p config.Project) ([]string, error)
	// DeleteBranch deletes branch; one already gone is forge.ErrNotFound.
	DeleteBranch(ctx context.Context, p config.Project, branch string) error
}

// wipBranch is a wip branch on the forge and the task it is named after.
type wipBranch struct {
	name string
	task model.TaskID
}

// sweepWip starts, for each project without one in flight, a pass that deletes the wip/<task> branches of ended
// tasks; every forge call runs off the loop and posts its answer back (SCENARIOS SW-21).
func (s *Scheduler) sweepWip(ctx context.Context) {
	if s.d.WipBranches == nil {
		return
	}
	for _, p := range s.projects {
		if s.wipBusy[p.Name] {
			continue
		}
		if s.wipBusy == nil {
			s.wipBusy = map[string]bool{}
		}
		s.wipBusy[p.Name] = true
		log := s.d.Log.With("project", p.Name)
		s.goCounted(ctx, log, func(ctx context.Context) {
			heads, err := s.d.WipBranches.WipHeads(ctx, p)
			s.post(ctx, func(ctx context.Context) { s.wipListed(ctx, p, heads, err) })
		})
	}
}

// wipListed reads the open PR list only when one of heads is due.
func (s *Scheduler) wipListed(ctx context.Context, p config.Project, heads []string, err error) {
	if err != nil {
		s.wipUnread(ctx, p, err)
		return
	}
	if len(s.wipDue(ctx, p, heads, nil)) == 0 {
		s.wipPassed(p)
		return
	}
	s.goCounted(ctx, s.d.Log.With("project", p.Name), func(ctx context.Context) {
		open, err := s.d.WipBranches.OpenHeads(ctx, p)
		s.post(ctx, func(ctx context.Context) {
			if err != nil {
				s.wipUnread(ctx, p, err)
				return
			}
			s.wipDelete(ctx, p, s.wipDue(ctx, p, heads, open))
		})
	})
}

// wipUnread ends the pass of p on a failed forge read.
func (s *Scheduler) wipUnread(ctx context.Context, p config.Project, err error) {
	s.d.Log.With("project", p.Name).WarnContext(ctx, "sched: wip sweep: read the forge; the branches stay", "err", err)
	s.wipPassed(p)
}

// wipPassed ends the pass of p.
func (s *Scheduler) wipPassed(p config.Project) {
	delete(s.wipBusy, p.Name)
	s.reapScans++
}

// wipDue picks at most ReapPerPass of heads to delete, those that never failed first; a branch that cannot be judged
// stays.
func (s *Scheduler) wipDue(ctx context.Context, p config.Project, heads, open []string) []wipBranch {
	if len(heads) == 0 {
		return nil
	}
	log := s.d.Log.With("project", p.Name)
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		log.ErrorContext(ctx, "sched: wip sweep: read the tasks", "err", err)
		return nil
	}
	resuming, err := s.wipResuming(ctx)
	if err != nil {
		log.ErrorContext(ctx, "sched: wip sweep: read the timers", "err", err)
		return nil
	}
	continued := map[string]bool{}
	for _, t := range tasks {
		if !t.State.Terminal() && !t.Superseded() && t.Branch != "" {
			continued[t.Branch] = true
		}
	}
	var due []wipBranch
	for _, branch := range heads {
		name, ok := strings.CutPrefix(branch, WipBranchPrefix)
		if !ok || continued[branch] || slices.Contains(open, branch) || s.reaper.wips[branch].waits(s.d.Clock.Now()) {
			continue
		}
		id := model.TaskID(name)
		t, err := s.d.Store.Task(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			s.wipUnknownBranch(ctx, log, branch)
			continue
		}
		if err != nil {
			log.ErrorContext(ctx, "sched: wip sweep: read the task", "task_id", name, "err", err)
			continue
		}
		if t.Project != p.Name || s.salvaging[id] || !wipEnded(t, resuming[id]) || s.wipLive(ctx, id) {
			continue
		}
		due = append(due, wipBranch{name: branch, task: id})
	}
	slices.SortStableFunc(due, func(a, b wipBranch) int {
		return boolCompare(s.reaper.wips[a.name].cause != "", s.reaper.wips[b.name].cause != "")
	})
	return due[:min(len(due), ReapPerPass)]
}

// wipEnded says whether t ended for good: done, canceled, superseded, or failed with no automatic resume pending.
func wipEnded(t model.Task, resuming bool) bool {
	switch {
	case t.State == model.TaskDone || t.State == model.TaskCanceled || t.Superseded():
		return true
	case t.State == model.TaskFailed:
		return !resuming
	}
	return false
}

// wipResuming is the set of tasks with an armed automatic resume.
func (s *Scheduler) wipResuming(ctx context.Context) (map[model.TaskID]bool, error) {
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return nil, err
	}
	resuming := map[model.TaskID]bool{}
	for _, t := range timers {
		if t.Kind == TimerAutoResume {
			resuming[t.TaskID] = true
		}
	}
	return resuming, nil
}

// wipUnknownBranch logs a branch of no known task once; it is never deleted.
func (s *Scheduler) wipUnknownBranch(ctx context.Context, log *slog.Logger, branch string) {
	if s.wipUnknown[branch] {
		return
	}
	if s.wipUnknown == nil {
		s.wipUnknown = map[string]bool{}
	}
	s.wipUnknown[branch] = true
	log.WarnContext(ctx, "sched: wip sweep: no task for this branch; it stays", "branch", branch)
}

// wipLive says whether a run of id is live; an unreadable run list counts as live, so the branch stays.
func (s *Scheduler) wipLive(ctx context.Context, id model.TaskID) bool {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		s.d.Log.With("task_id", string(id)).ErrorContext(ctx, "sched: wip sweep: read the runs", "err", err)
		return true
	}
	return slices.ContainsFunc(runs, func(r model.Run) bool { return !r.State.Terminal() })
}

// wipDelete deletes due off the loop and records each answer on it.
func (s *Scheduler) wipDelete(ctx context.Context, p config.Project, due []wipBranch) {
	if len(due) == 0 {
		s.wipPassed(p)
		return
	}
	log := s.d.Log.With("project", p.Name)
	s.goCounted(ctx, log, func(ctx context.Context) {
		errs := make([]error, len(due))
		for i, b := range due {
			errs[i] = s.d.WipBranches.DeleteBranch(ctx, p, b.name)
		}
		s.post(ctx, func(ctx context.Context) {
			for i, b := range due {
				s.wipDeleted(ctx, p, b, errs[i])
			}
			s.wipPassed(p)
		})
	})
}

// wipDeleted records one delete: a deletion is a wip_branch_deleted event, a branch already gone nothing, a failure
// one resource_kept event per distinct error.
func (s *Scheduler) wipDeleted(ctx context.Context, p config.Project, b wipBranch, err error) {
	log := s.d.Log.With("project", p.Name, "task_id", string(b.task))
	switch {
	case errors.Is(err, forge.ErrNotFound):
		delete(s.reaper.wips, b.name)
	case err != nil:
		prev := s.reaper.wips[b.name]
		next := prev.again(s.reaper.began, config.HostLocal, err.Error())
		if prev.cause != next.cause {
			log.WarnContext(ctx, "sched: wip sweep: the forge kept the branch", "branch", b.name, "err", err)
			if !s.wipEvent(ctx, log, p, b.task, model.EventResourceKept,
				fmt.Sprintf("branch %s stays on the forge, tried again within the hour: %v", b.name, err)) {
				next.cause = prev.cause
			}
		}
		s.reaper.wips[b.name] = next
	default:
		delete(s.reaper.wips, b.name)
		s.wipEvent(ctx, log, p, b.task, model.EventWipBranchDeleted, "deleted branch "+b.name+" on the forge")
	}
}

// wipEvent appends one event of the sweep and says whether it was stored.
func (s *Scheduler) wipEvent(ctx context.Context, log *slog.Logger, p config.Project, id model.TaskID, typ model.EventType, detail string) bool {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: p.Name, TaskID: id, Detail: detail})
		return err
	})
	if err != nil {
		log.ErrorContext(ctx, "sched: wip sweep: record the event", "type", string(typ), "err", err)
	}
	return err == nil
}
