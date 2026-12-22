package sched

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// The texts of a paused run's saved work and of a run that only ships its branch (SCENARIOS AW-51 to AW-53).
const (
	// runsUsedFormat and runsExtraFormat render the runs a task used against max_runs_per_task.
	runsUsedFormat  = "%d of %d runs used"
	runsExtraFormat = "%d of %d runs used, %d extra granted by the owner"
	// The parts of a work_saved detail.
	savedPart     = "committed the uncommitted work as %s and pushed %s"
	unsavedPart   = "could not save the work: %v"
	cleanPart     = "nothing uncommitted; unpushed commits pushed to %s"
	commitsPart   = "%d commits past origin/%s"
	unreadCommits = "commits unreadable: %v"
	// shipNote is the open note of a run the owner resumed to ship the branch as it is, with the base.
	shipNote = "Your only job in this run: merge `origin/%s` into the branch, run the CI mirror until it passes, " +
		"push and open the PR with the current state. Start no new work; list what is unfinished in the PR body."
)

// runsUsed renders n runs against limit; runs past the limit are extra runs the owner granted by resuming.
func runsUsed(n, limit int) string {
	if n <= limit {
		return fmt.Sprintf(runsUsedFormat, n, limit)
	}
	return fmt.Sprintf(runsExtraFormat, limit, limit, n-limit)
}

// closeSaving closes the pane of a paused run like closePane, then saves its work, reads its branch and records
// both as work_saved before the stuck question is asked, so the question recommends from facts (SCENARIOS AW-51).
// A run without a worktree or branch work closes plainly.
func (s *Scheduler) closeSaving(ctx context.Context, p config.Project, run model.Run) {
	tree, ok := s.savingTree(ctx, p, run)
	if !ok {
		s.closePane(ctx, p, run)
		return
	}
	s.saveClosed(ctx, p, run, tree, nil)
}

// savingTree is the worktree whose work a pause of run saves; ok is false when there is none to save.
func (s *Scheduler) savingTree(ctx context.Context, p config.Project, run model.Run) (worktree.Tree, bool) {
	var tree worktree.Tree
	var hasTree bool
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err == nil {
		tree, hasTree, err = s.treeFor(ctx, p, task, run.Hint)
	}
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: read the task or worktree of a paused run; its pane closes without saving its work", "err", err)
	}
	return tree, err == nil && hasTree && s.d.Branches != nil && !s.closing[run.ID]
}

// saveClosed stops the worker of run, saves its work and records it; a review pause rp is then settled by the head
// the save left on origin.
func (s *Scheduler) saveClosed(ctx context.Context, p config.Project, run model.Run, tree worktree.Tree,
	rp *reviewPause) {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	if rp == nil {
		// A review pause keeps its reported run, and a live run stays observed.
		s.unwatch(run.ID)
	}
	h := handle(p.Name, run)
	branch := cmp.Or(run.Branch, tree.Branch)
	s.closing[run.ID], s.saving[run.TaskID] = true, true
	s.goCounted(ctx, log, func(ctx context.Context) {
		stopErr := s.d.Runtime.Stop(ctx, h)
		var detail string
		var attrs model.Attrs
		if stopErr == nil {
			detail, attrs = s.readSaved(ctx, p, run, tree.Path, branch)
			detail = rp.readHead(ctx, s.d.Branches, tree.Path, branch, detail)
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.closing, run.ID)
			delete(s.saving, run.TaskID)
			if ctx.Err() != nil {
				return
			}
			if err := s.markClosed(ctx, run, stopErr); err != nil {
				log.ErrorContext(ctx, paneCloseByHand, "agent", h.Agent, "pane", h.Pane, "err", err)
				s.endUnsaved(ctx, run, rp)
				s.reask(ctx, run.TaskID)
				return
			}
			log.InfoContext(ctx, WorkerClosedLog, "agent", h.Agent, "pane", h.Pane)
			s.recordSaved(ctx, p, run, detail, attrs, rp)
		})
	})
}

// readSaved saves the stopped run's work and reads its branch, off the loop; it returns the work_saved detail and
// attrs, without commits when the branch is unreadable.
func (s *Scheduler) readSaved(ctx context.Context, p config.Project, run model.Run, tree, branch string) (string,
	model.Attrs) {
	var parts []string
	switch hash, err := s.saveBranch(ctx, p, run, tree, branch); {
	case err != nil:
		parts = append(parts, fmt.Sprintf(unsavedPart, err))
	case hash != "":
		parts = append(parts, fmt.Sprintf(savedPart, hash, branch))
	default:
		parts = append(parts, fmt.Sprintf(cleanPart, branch))
	}
	l, err := s.d.Branches.Log(ctx, p, tree)
	if err != nil {
		return strings.Join(append(parts, fmt.Sprintf(unreadCommits, err)), "; "), nil
	}
	parts = append(parts, fmt.Sprintf(commitsPart, len(l.Commits), p.Base))
	return strings.Join(parts, "; "), model.Attrs{model.AttrCommits: strconv.Itoa(len(l.Commits))}
}

// recordSaved appends the work_saved of run and, in the same transaction, asks the stuck question or, for a review
// pause rp whose head moved, sends the task back to its gate.
func (s *Scheduler) recordSaved(ctx context.Context, p config.Project, run model.Run, detail string,
	attrs model.Attrs, rp *reviewPause) {
	regate := false
	write := func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventWorkSaved, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: model.CapField(detail), Attrs: attrs})
		if err != nil || rp == nil {
			return err
		}
		regate, err = rp.settle(ctx, tx, run)
		return err
	}
	defer func() {
		if !regate {
			s.unwatch(run.ID)
		}
	}()
	var err error
	if s.d.Owner != nil {
		_, err = s.d.Owner.AskStuckWith(ctx, run.TaskID, model.StopOther, write)
	} else {
		err = s.d.Store.Transition(ctx, write)
	}
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: cannot record the saved work", "err", err)
		return
	}
	if regate {
		s.gateSaved(ctx, p, run, rp)
	}
}
