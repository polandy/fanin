package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// WipForge reads and deletes branches on a project's forge; cmd/fanind's forges is the real one.
type WipForge interface {
	// OpenHeads lists the head branches of the project's open PRs; a failed read is an error, never "none".
	OpenHeads(ctx context.Context, p config.Project) ([]string, error)
	// DeleteBranch deletes branch; one already gone is forge.ErrNotFound.
	DeleteBranch(ctx context.Context, p config.Project, branch string) error
}

// sweepWip deletes the wip/<task> branch of each task that ended done, canceled or superseded once none of its runs
// is live, no PR of the branch is open and no open task continues it; a failed delete is one event and is tried
// again on the next pass (SCENARIOS SW-21).
func (s *Scheduler) sweepWip(ctx context.Context) {
	if s.d.WipBranches == nil {
		return
	}
	budget := ReapPerPass
	for _, p := range s.projects {
		if budget <= 0 {
			return
		}
		budget -= s.sweepWipProject(ctx, p, budget)
	}
}

// sweepWipProject tries at most budget branches of p and returns how many it tried.
func (s *Scheduler) sweepWipProject(ctx context.Context, p config.Project, budget int) int {
	log := s.d.Log.With("project", p.Name)
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		log.ErrorContext(ctx, "sched: wip sweep: read the tasks", "err", err)
		return 0
	}
	continued := map[string]bool{}
	for _, t := range tasks {
		if !t.State.Terminal() && t.Branch != "" {
			continued[t.Branch] = true
		}
	}
	var open map[string]bool
	tried := 0
	for _, t := range tasks {
		branch := WipBranchPrefix + string(t.ID)
		if tried >= budget || !s.wipDue(t) || continued[branch] || s.wipLive(ctx, t.ID) {
			continue
		}
		tried++
		s.reapScans++
		if open == nil {
			if open = s.openHeads(ctx, p); open == nil {
				return tried
			}
		}
		if !open[branch] {
			s.deleteWip(ctx, p, t.ID, branch)
		}
	}
	return tried
}

// openHeads is the set of head branches of p's open PRs; nil when the forge could not be read.
func (s *Scheduler) openHeads(ctx context.Context, p config.Project) map[string]bool {
	heads, err := s.d.WipBranches.OpenHeads(ctx, p)
	if err != nil {
		s.d.Log.With("project", p.Name).WarnContext(ctx, "sched: wip sweep: read the open PRs; the branches stay", "err", err)
		return nil
	}
	open := make(map[string]bool, len(heads))
	for _, h := range heads {
		open[h] = true
	}
	return open
}

// wipLive says whether a run of id is live; an unreadable run list counts as live, so the branch stays.
func (s *Scheduler) wipLive(ctx context.Context, id model.TaskID) bool {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		s.d.Log.With("task_id", string(id)).ErrorContext(ctx, "sched: wip sweep: read the runs", "err", err)
		return true
	}
	return liveRun(runs)
}

// wipDue says whether t ended in a way that leaves its wip branch to delete, and was not handled yet.
func (s *Scheduler) wipDue(t model.Task) bool {
	if t.Shape != model.ShapePR || s.wipGone[t.ID] || s.salvaging[t.ID] {
		return false
	}
	return t.State == model.TaskDone || t.State == model.TaskCanceled || (t.State.Terminal() && t.SupersededBy != "")
}

func liveRun(runs []model.Run) bool {
	for _, r := range runs {
		if !r.State.Terminal() {
			return true
		}
	}
	return false
}

// deleteWip deletes branch and records the outcome: a deletion is one wip_branch_deleted event, a branch already
// gone nothing, a failure one resource_kept event per distinct error.
func (s *Scheduler) deleteWip(ctx context.Context, p config.Project, id model.TaskID, branch string) {
	log := s.d.Log.With("project", p.Name, "task_id", string(id))
	err := s.d.WipBranches.DeleteBranch(ctx, p, branch)
	switch {
	case errors.Is(err, forge.ErrNotFound):
		s.markWipGone(id)
	case err != nil:
		log.WarnContext(ctx, "sched: wip sweep: the forge kept the branch", "branch", branch, "err", err)
		if s.wipErr[id] == err.Error() {
			return
		}
		if s.wipEvent(ctx, log, p, id, model.EventResourceKept,
			fmt.Sprintf("branch %s stays on the forge, tried again on the next pass: %v", branch, err)) {
			if s.wipErr == nil {
				s.wipErr = map[model.TaskID]string{}
			}
			s.wipErr[id] = err.Error()
		}
	default:
		s.wipEvent(ctx, log, p, id, model.EventWipBranchDeleted, "deleted branch "+branch+" on the forge")
		s.markWipGone(id)
	}
}

func (s *Scheduler) markWipGone(id model.TaskID) {
	if s.wipGone == nil {
		s.wipGone = map[model.TaskID]bool{}
	}
	s.wipGone[id] = true
	delete(s.wipErr, id)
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
