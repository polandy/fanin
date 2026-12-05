package api

import (
	"cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// waitFacts is what setWaiting reads besides the snapshot: the open tasks, the done ones, the pile-up and hold
// skips of the queued tasks, the open questions and the tasks that have a run.
type waitFacts struct {
	tasks     []model.Task
	done      []model.Task
	skips     map[string]model.Skip
	questions []model.OwnerQuestion
	started   map[model.TaskID]bool
}

// setWaiting gives every queued task of snap its waiting reason and every project the line why nothing starts there
// (SCENARIOS UI-R15). The reasons come from model.WaitingOf, next to the rules that cause them.
func setWaiting(snap *wire.Snapshot, f waitFacts) {
	open := make(map[model.TaskID]model.Task, len(f.tasks))
	for _, t := range f.tasks {
		open[t.ID] = t
	}
	done := make(map[model.TaskID]bool, len(f.done))
	for _, t := range f.done {
		done[t.ID] = true
	}
	asked := map[model.TaskID]bool{}
	for _, q := range f.questions {
		asked[model.TaskID(q.TaskID)] = true
	}
	skips := make(map[model.TaskID]model.Skip, len(f.skips))
	for id, sk := range f.skips {
		skips[model.TaskID(id)] = sk
	}
	info := map[string]wire.ProjectInfo{}
	for _, p := range snap.ProjectInfo {
		info[p.Name] = p
	}
	ready := map[string][]model.Waiting{}
	startable := map[string]bool{}
	for i, dto := range snap.Tasks {
		t, ok := open[model.TaskID(dto.ID)]
		if !ok || t.State != model.TaskQueued {
			continue
		}
		p := info[t.Project]
		in := model.WaitInput{Open: open, Done: done, Skips: skips, Asked: asked, Started: f.started, Paused: p.Paused,
			Slots: p.SlotsUsed, MaxParallel: p.MaxParallel, ActiveLimit: cmp.Or(p.MaxActivePRs, model.DefaultMaxActivePRs)}
		w, waits := model.WaitingOf(t, in)
		if waits {
			snap.Tasks[i].Waiting = &wire.Waiting{Kind: string(w.Kind), Short: w.Short, Text: w.Text, Root: string(w.Root)}
		}
		if !openAfterOf(t, done) {
			if waits {
				ready[t.Project] = append(ready[t.Project], w)
			} else {
				startable[t.Project] = true
			}
		}
	}
	running := map[string]bool{}
	for _, t := range f.tasks {
		running[t.Project] = running[t.Project] || t.State == model.TaskRunning
	}
	for i, p := range snap.ProjectInfo {
		if startable[p.Name] {
			continue
		}
		snap.ProjectInfo[i].WhyNothing = model.WhyNothingStarts(ready[p.Name], p.SlotsUsed > 0 || running[p.Name])
	}
}

// openAfterOf is true while a task t waits for is not done.
func openAfterOf(t model.Task, done map[model.TaskID]bool) bool {
	for _, id := range t.After {
		if !done[id] {
			return true
		}
	}
	return false
}
