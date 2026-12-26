package sched

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// queueBoard holds the last queue view of each project and the usage board; the loop writes them and the API reads
// them.
type queueBoard struct {
	mu    sync.Mutex
	views map[string]model.ProjectQueue
	usage usageBoard
}

// Queues returns the last published queue of each project that has one, by project name (SCENARIOS CH-47). It reads
// only the board, so any goroutine may call it.
func (s *Scheduler) Queues() []model.ProjectQueue {
	s.queueView.mu.Lock()
	defer s.queueView.mu.Unlock()
	out := slices.Collect(maps.Values(s.queueView.views))
	slices.SortFunc(out, func(a, b model.ProjectQueue) int { return strings.Compare(a.Project, b.Project) })
	return out
}

// publishQueue stores p's queue: the ready tasks in the picker's order (sortPickOrder), then the other queued ones.
func (s *Scheduler) publishQueue(p config.Project, ready []model.Task, overlap map[model.TaskID]bool, wi model.WaitInput,
	queued []model.Task, waits map[model.TaskID]model.Waiting) {
	ordered := slices.Clone(ready)
	sortPickOrder(ordered, overlap)
	v := model.ProjectQueue{Project: p.Name, Paused: wi.Paused, Slots: wi.Slots, MaxParallel: p.MaxParallel,
		Entries: []model.QueueEntry{}}
	place := map[model.TaskID]bool{}
	entry := func(t model.Task, pos int) {
		e := model.QueueEntry{Task: t, Position: pos, Overlap: overlap[t.ID]}
		if w, ok := waits[t.ID]; ok {
			e.Wait = &w
		}
		v.Entries = append(v.Entries, e)
		place[t.ID] = true
	}
	for i, t := range ordered {
		entry(t, i+1)
	}
	rest := slices.DeleteFunc(slices.Clone(queued), func(t model.Task) bool { return place[t.ID] })
	slices.SortStableFunc(rest, model.CompareQueue)
	for _, t := range rest {
		entry(t, 0)
	}
	s.queueView.mu.Lock()
	defer s.queueView.mu.Unlock()
	if s.queueView.views == nil {
		s.queueView.views = map[string]model.ProjectQueue{}
	}
	s.queueView.views[p.Name] = v
}

// sortPickOrder orders ready tasks as nextTask tries them; the queue view publishes the same order.
func sortPickOrder(ready []model.Task, overlap map[model.TaskID]bool) {
	slices.SortStableFunc(ready, func(a, b model.Task) int {
		return cmp.Or(model.CompareHead(a, b), boolOrder(overlap[a.ID])-boolOrder(overlap[b.ID]), model.CompareLane(a, b),
			model.CompareRank(a, b))
	})
}

// sameOrder is true when two reads of a project's tasks hold the same queued tasks with the same pick keys.
func sameOrder(a, b []model.Task) bool {
	return slices.EqualFunc(queuedOf(a), queuedOf(b), func(x, y model.Task) bool {
		return model.CompareQueue(x, y) == 0 && x.FixLaneSeq == y.FixLaneSeq
	})
}

// queuedOf returns the queued ones of tasks, in the same order.
func queuedOf(tasks []model.Task) []model.Task {
	var queued []model.Task
	for _, t := range tasks {
		if t.State == model.TaskQueued {
			queued = append(queued, t)
		}
	}
	return queued
}
