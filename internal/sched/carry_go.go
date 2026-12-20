package sched

import (
	"context"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// carriedHead returns the PR's current head when the owner's go for approved still covers it: the push only merged
// the base. Any other new commit, or anything unreadable, returns "" and the new head asks for a go (MG-33).
func (s *Scheduler) carriedHead(ctx context.Context, j mergeJob, approved string) string {
	if j.goHead == "" || approved != j.goHead {
		return ""
	}
	return s.baseMergedHead(ctx, j, approved)
}

// baseMergedHead returns the PR's current head when it differs from approved only by merge commits (fanind's own
// base sync); "" for any other move or anything unreadable.
func (s *Scheduler) baseMergedHead(ctx context.Context, j mergeJob, approved string) string {
	bm, ok := s.d.Branches.(BaseMerges)
	if !ok || s.d.Gates == nil {
		return ""
	}
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	task, err := s.d.Store.Task(ctx, j.run.TaskID)
	if err != nil {
		log.WarnContext(ctx, "sched: go not carried: task unreadable; it asks again", "err", err)
		return ""
	}
	tree, has, err := s.treeFor(ctx, j.p, task, j.run.Hint)
	if err != nil || !has {
		log.WarnContext(ctx, "sched: go not carried: worktree unreadable; it asks again", "err", err)
		return ""
	}
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err != nil {
		log.WarnContext(ctx, "sched: go not carried: forge unreadable; it asks again", "err", err)
		return ""
	}
	pr, err := r.PR(ctx, target.Repo, target.Number)
	if err != nil || pr.State != forge.StateOpen || pr.HeadSHA == "" || pr.HeadSHA == approved {
		return ""
	}
	only, err := bm.OnlyMerges(ctx, tree.Path, approved, pr.HeadSHA)
	if err != nil || !only {
		log.InfoContext(ctx, "sched: go not carried: the new head holds more than a base merge", "from", approved,
			"head", pr.HeadSHA, "err", err)
		return ""
	}
	return pr.HeadSHA
}

// keepGo drops the go of task id for the moved head, or moves it to carry when that head only merges the base.
func (s *Scheduler) keepGo(id model.TaskID, carry string) {
	delete(s.goHead, id)
	if carry != "" {
		s.goHead[id], s.goAgain[id] = carry, true
	}
}
