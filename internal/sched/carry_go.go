package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// movedEnd ends a merge the forge refused for a moved head: own when the new head differs from head only by merge
// commits (fanind's base sync, MG-37), and carry when the owner's go for head still covers it (MG-33). Any other
// new commit, or anything unreadable, counts as a worker move and the new head asks for a go.
func (s *Scheduler) movedEnd(ctx context.Context, j mergeJob, head string) mergeEnd {
	cur := s.baseMergedHead(ctx, j, head)
	end := mergeEnd{moved: true, own: cur != ""}
	if j.goHead != "" && head == j.goHead {
		end.carry = cur
	}
	return end
}

// baseMergedHead returns the PR's current head when it differs from approved only by merge commits (fanind's own
// base sync); "" for any other move or anything unreadable.
func (s *Scheduler) baseMergedHead(ctx context.Context, j mergeJob, approved string) string {
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	cur, err := s.openHead(ctx, j)
	if err != nil {
		log.WarnContext(ctx, "sched: go not carried: head unreadable; it asks again", "err", err)
		return ""
	}
	if cur == "" || cur == approved {
		return ""
	}
	only, err := s.onlyMerges(ctx, j.p, j.run, approved, cur)
	if err != nil || !only {
		log.InfoContext(ctx, "sched: go not carried: the new head holds more than a base merge", "from", approved,
			"head", cur, "err", err)
		return ""
	}
	return cur
}

// openHead reads the head of j's PR; "" when the PR is not open or no gate reads the forge.
func (s *Scheduler) openHead(ctx context.Context, j mergeJob) (string, error) {
	if s.d.Gates == nil {
		return "", nil
	}
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err != nil {
		return "", fmt.Errorf("sched: read the forge of %s: %w", j.ref(), err)
	}
	pr, err := r.PR(ctx, target.Repo, target.Number)
	if err != nil {
		return "", fmt.Errorf("sched: read the head of %s: %w", j.ref(), err)
	}
	if pr.State != forge.StateOpen {
		return "", nil
	}
	return pr.HeadSHA, nil
}

// onlyMerges reports whether to adds only merge commits to from in the worktree of run's task; false when the branch
// work cannot compare or the task has no worktree.
func (s *Scheduler) onlyMerges(ctx context.Context, p config.Project, run model.Run, from, to string) (bool, error) {
	bm, ok := s.d.Branches.(BaseMerges)
	if !ok {
		return false, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	tree, has, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil || !has {
		return false, err
	}
	return bm.OnlyMerges(ctx, tree.Path, from, to)
}

// keepGo drops the go of task id for the moved head, or moves it to carry when that head only merges the base.
func (s *Scheduler) keepGo(id model.TaskID, carry string) {
	delete(s.goHead, id)
	if carry != "" {
		s.goHead[id], s.goAgain[id] = carry, true
	}
}
