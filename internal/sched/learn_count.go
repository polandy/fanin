package sched

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// causeHit is one occurrence of a cause in a task; rows of one cause are oldest first.
type causeHit struct {
	task model.TaskID
	at   time.Time
}

// causeHits reads the reds and owner workarounds of p in (from, to] by cause, without learn tasks.
func (s *Scheduler) causeHits(ctx context.Context, p config.Project, from, to time.Time) (
	map[model.RedCause][]causeHit, []model.InterventionRow, error) {
	reds, err := s.d.Store.LearnReds(ctx, p.Name, from, to)
	if err != nil {
		return nil, nil, err
	}
	ivs, err := s.d.Store.LearnInterventions(ctx, p.Name, from, to)
	if err != nil {
		return nil, nil, err
	}
	hits := map[model.RedCause][]causeHit{}
	for _, r := range reds {
		if r.Cause.Lesson() {
			hits[r.Cause] = append(hits[r.Cause], causeHit{r.TaskID, r.At})
		}
	}
	for _, r := range ivs {
		if c := model.RedCause(r.Kind); c.Intervention() {
			hits[c] = append(hits[c], causeHit{r.TaskID, r.At})
		}
	}
	return hits, ivs, nil
}

// distinctTasks counts the tasks of hits after since; an event without a task counts nothing.
func distinctTasks(hits []causeHit, since time.Time) int {
	tasks := map[model.TaskID]bool{}
	for _, h := range hits {
		if h.task != "" && h.at.After(since) {
			tasks[h.task] = true
		}
	}
	return len(tasks)
}

// hitsAfter counts the hits after since.
func hitsAfter(hits []causeHit, since time.Time) int {
	n := 0
	for _, h := range hits {
		if h.at.After(since) {
			n++
		}
	}
	return n
}

// learnCandidate is the cause of p, with its evidence, that the most tasks hit among those at learn.threshold with no
// learn task open or cooling down; a tie takes the key that sorts first. Its Cause is "" when there is none
// (SCENARIOS LR-25, LR-31).
func (s *Scheduler) learnCandidate(ctx context.Context, p config.Project, now time.Time) (learn.Vars, error) {
	window := p.Lessons.Window.Std()
	hits, ivs, err := s.causeHits(ctx, p, now.Add(-window), now)
	if err != nil {
		return learn.Vars{}, err
	}
	best := learn.Vars{Project: p.Name, Threshold: p.Learn.Threshold, Window: window,
		AllowedPaths: p.Learn.AllowedPaths}
	var bestSince time.Time
	// Sorted, so that a tie keeps the key that sorts first.
	for _, cause := range slices.Sorted(maps.Keys(hits)) {
		list := hits[cause]
		if distinctTasks(list, now.Add(-window)) < p.Learn.Threshold {
			continue
		}
		rows, err := s.d.Store.LearnOf(ctx, p.Name, cause)
		if err != nil {
			return learn.Vars{}, err
		}
		state, since := learn.Decide(rows, now, window)
		if state != learn.Count {
			continue
		}
		n := distinctTasks(list, since)
		if n < p.Learn.Threshold || n <= best.Count {
			continue
		}
		best.Cause, best.Count, best.Hits, bestSince = cause, n, hitsAfter(list, since), since
	}
	if best.Cause == "" {
		return best, nil
	}
	if best.Cause.Intervention() {
		best.Interventions = newestInterventions(ivs, best.Cause, bestSince, p.Learn.Evidence)
		return best, nil
	}
	return best, s.redEvidence(ctx, p, &best, bestSince, now)
}

// newestInterventions is the newest n workarounds of kind after since, newest first (SCENARIOS LR-10).
func newestInterventions(rows []model.InterventionRow, kind model.RedCause, since time.Time,
	n int) []model.InterventionRow {
	rows = slices.DeleteFunc(slices.Clone(rows), func(r model.InterventionRow) bool {
		return r.Kind != string(kind) || !r.At.After(since)
	})
	slices.Reverse(rows)
	return rows[:min(len(rows), n)]
}

// redEvidence loads the verdict texts and stored lessons of v.Cause into v.
func (s *Scheduler) redEvidence(ctx context.Context, p config.Project, v *learn.Vars, since, now time.Time) error {
	var err error
	if v.Evidence, err = s.d.Store.RedEvidence(ctx, p.Name, v.Cause, since, now, p.Learn.Evidence); err != nil {
		return err
	}
	if p.Lessons.MemoryChars > 0 {
		if v.Lessons, err = s.d.Store.LearnEntries(ctx, p.Name); err != nil {
			return err
		}
	}
	return nil
}
