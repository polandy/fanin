package renderfixture

import (
	"cmp"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// queue is the fixture's GET /api/v1/queue: per project its queued tasks, the ready ones by priority, rank and id with
// a position, then the ones that wait on an after; each wait is model.WaitingOf over the fixture's tasks.
func (f *Fixture) queue() []model.ProjectQueue {
	done := make(map[model.TaskID]bool, len(f.Done))
	for _, t := range f.Done {
		done[t.ID] = true
	}
	asked := make(map[model.TaskID]bool, len(f.Questions))
	for _, q := range f.Questions {
		asked[q.TaskID] = true
	}
	out := make([]model.ProjectQueue, 0, len(f.Projects))
	for _, name := range f.Projects {
		var info Project
		if i := slices.IndexFunc(f.ProjectInfo, func(p Project) bool { return p.Name == name }); i >= 0 {
			info = f.ProjectInfo[i]
		}
		in := model.WaitInput{Open: map[model.TaskID]model.Task{}, Done: done, Asked: asked, Paused: info.Paused, MaxParallel: info.MaxParallel}
		var queued []model.Task
		for _, t := range f.Tasks {
			if t.Project != name {
				continue
			}
			in.Open[t.ID] = t
			switch t.State {
			case model.TaskRunning:
				in.Slots++
			case model.TaskQueued:
				queued = append(queued, t)
			}
		}
		slices.SortFunc(queued, func(a, b model.Task) int {
			return cmp.Or(cmp.Compare(prioOrder(a.Priority), prioOrder(b.Priority)), cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.ID, b.ID))
		})
		q := model.ProjectQueue{Project: name, Paused: in.Paused, Slots: in.Slots, MaxParallel: in.MaxParallel}
		var waiting []model.QueueEntry
		for _, t := range queued {
			e := model.QueueEntry{Task: t}
			if w, ok := model.WaitingOf(t, in); ok {
				e.Wait = &w
			}
			if e.Wait != nil && e.Wait.Kind == model.WaitPredecessor {
				waiting = append(waiting, e)
				continue
			}
			e.Position = len(q.Entries) + 1
			q.Entries = append(q.Entries, e)
		}
		q.Entries = append(q.Entries, waiting...)
		out = append(out, q)
	}
	return out
}

func prioOrder(p model.Priority) int {
	if p == model.PriorityHigh {
		return 0
	}
	return 1
}
