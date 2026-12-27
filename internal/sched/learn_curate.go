package sched

import (
	"context"
	"os"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const curateQueuedLog = "curate task queued"

// curate queues one curate task for p once learn.curate_after learn tasks merged since the last curate task, or the
// instructions are over learn.instruction_budget with a learn merge since; never while one is open (SCENARIOS LR-15
// to LR-17).
func (s *Scheduler) curate(ctx context.Context, p config.Project) error {
	if len(p.Learn.AllowedPaths) == 0 {
		return nil
	}
	last, ok, err := s.d.Store.LastLabeled(ctx, p.Name, learn.LabelCurate)
	if err != nil || ok && curateOpen(last) {
		return err
	}
	merged, err := s.d.Store.LearnMerged(ctx, p.Name)
	if err != nil {
		return err
	}
	if ok {
		merged = slices.DeleteFunc(merged, func(r model.LearnRow) bool { return r.MergedAt.Before(last.CreatedAt) })
	}
	c := learn.Curate{Project: p.Name, AllowedPaths: p.Learn.AllowedPaths, Merges: merged,
		CurateAfter: p.Learn.CurateAfter, Budget: p.Learn.InstructionBudget}
	if c.Budget > 0 && len(merged) > 0 {
		if c.Chars, err = learn.InstructionChars(os.DirFS(p.Path), p.Learn.AllowedPaths); err != nil {
			return err
		}
	}
	if !learn.CurateDue(len(merged), c.CurateAfter, c.Chars, c.Budget) {
		return nil
	}
	if p.Lessons.MemoryChars > 0 {
		if c.Lessons, err = s.d.Store.LearnEntries(ctx, p.Name); err != nil {
			return err
		}
	}
	var id model.TaskID
	skip := learnSkip{}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		id, skip = "", learnSkip{}
		now, ok, err := tx.LastLabeled(ctx, p.Name, learn.LabelCurate)
		if err != nil || ok && (curateOpen(now) || now.ID != last.ID) {
			return err
		}
		if skip, err = learnLimit(ctx, tx, p, ""); err != nil || skip.reason != "" {
			return err
		}
		if id, err = tx.NextTaskID(ctx, p.Name); err != nil {
			return err
		}
		return tx.CreateTask(ctx, model.Task{ID: id, Project: p.Name, Shape: model.ShapePR, Title: learn.CurateTitle,
			Prompt: learn.CurateText(c), OwnerTask: true,
			Priority: model.PriorityHigh, Labels: []string{model.LabelLearn, learn.LabelCurate},
			AllowedPaths: p.Learn.AllowedPaths})
	})
	if err != nil {
		return err
	}
	s.learnSkipped(ctx, p, learn.LabelCurate, skip)
	if id == "" {
		return nil
	}
	s.logFor(p.Name, id, "").InfoContext(ctx, curateQueuedLog, "merges", len(merged), "chars", c.Chars,
		"budget", c.Budget)
	return nil
}

// curateOpen reports whether curate task t has not ended: neither terminal nor failed.
func curateOpen(t model.Task) bool { return !t.State.Terminal() && t.State != model.TaskFailed }

// fold drops the lessons the merged curate task's PR body folds, in tx; another task folds nothing (SCENARIOS LR-19).
func fold(ctx context.Context, tx *store.Tx, project string, task model.TaskID, body string) (int, error) {
	t, err := tx.Task(ctx, task)
	if err != nil || !slices.Contains(t.Labels, learn.LabelCurate) {
		return 0, err
	}
	mem, err := tx.LearnEntries(ctx, project)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range learn.Folded(body) {
		if !slices.ContainsFunc(mem, func(e model.LearnEntry) bool { return e.ID == id }) {
			continue
		}
		if err := tx.DeleteLearnEntry(ctx, project, id); err != nil {
			return n, err
		}
		mem = slices.DeleteFunc(mem, func(e model.LearnEntry) bool { return e.ID == id })
		n++
	}
	return n, nil
}
