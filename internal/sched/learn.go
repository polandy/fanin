package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// memory is the lessons-memory block of p's prompts (SCENARIOS RC-12). It is advice, so an unreadable store is
// logged and gives none.
func (s *Scheduler) memory(ctx context.Context, p config.Project) string {
	if p.Lessons.MemoryChars <= 0 {
		return ""
	}
	list, err := s.d.Store.LearnEntries(ctx, p.Name)
	if err != nil {
		s.logFor(p.Name, "", "").WarnContext(ctx, "sched: lessons memory unreadable; prompt without it", "err", err)
		return ""
	}
	return learn.Section(list)
}

// taskMemory is the lessons-memory block of a PR task's worker prompt; other shapes open no PR and get none.
func (s *Scheduler) taskMemory(ctx context.Context, p config.Project, task model.Task) string {
	if task.Shape != model.ShapePR {
		return ""
	}
	return s.memory(ctx, p)
}

// learnFrom stores the Lessons section of j's merged PR in the project's lessons memory and, for a curate task, drops
// the lessons its body folds (SCENARIOS RC-8, LR-19). The merge
// stands whatever happens here: an unreadable PR or store is logged and learns nothing.
func (s *Scheduler) learnFrom(ctx context.Context, j mergeJob) {
	s.noteRevertMerged(ctx, j)
	if j.p.Lessons.MemoryChars <= 0 || s.d.Gates == nil {
		return
	}
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	if err != nil {
		log.WarnContext(ctx, "sched: merged PR unreadable; no lessons learned", "pr", j.ref(), "err", err)
		return
	}
	pr, err := r.PR(ctx, target.Repo, target.Number)
	if err != nil {
		log.WarnContext(ctx, "sched: merged PR unreadable; no lessons learned", "pr", j.ref(), "err", err)
		return
	}
	var res learn.Result
	folded := 0
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) (err error) {
		if folded, err = fold(ctx, tx, j.p.Name, j.run.TaskID, pr.Body); err != nil {
			return err
		}
		res, err = learn.Learn(ctx, tx, learn.Source{Project: j.p.Name, Task: j.run.TaskID, PR: j.pr,
			MergedAt: tx.Now()}, pr.Body, j.p.Lessons.MemoryChars)
		return err
	})
	if err != nil {
		log.WarnContext(ctx, "sched: lessons not stored", "pr", j.ref(), "err", err)
		return
	}
	if folded > 0 {
		log.InfoContext(ctx, "sched: folded lessons dropped", "pr", j.ref(), "folded", folded)
	}
	if res != (learn.Result{}) {
		log.InfoContext(ctx, "sched: lessons learned", "pr", j.ref(), "added", res.Added,
			"strengthened", res.Strengthened, "malformed", res.Malformed, "rejected", res.Rejected,
			"evicted", res.Evicted)
	}
}
