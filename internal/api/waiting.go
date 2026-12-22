package api

import (
	"cmp"
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// waitFacts is what setWaiting reads besides the snapshot: the open tasks, the ids of the done ones they wait on, the pile-up and hold
// skips of the queued tasks, the open questions and the fix lane holders of each project.
type waitFacts struct {
	tasks       []model.Task
	done        map[model.TaskID]bool
	hooks       map[model.TaskID]model.HookOutcome
	skips       map[string]model.Skip
	questions   []model.OwnerQuestion
	laneHolders map[string][]model.TaskID
}

// setWaiting gives every queued task of snap its waiting reason and every project the line why nothing starts there
// (SCENARIOS UI-R15). The reasons come from model.WaitingOf, next to the rules that cause them.
func setWaiting(snap *wire.Snapshot, f waitFacts) {
	open := make(map[model.TaskID]model.Task, len(f.tasks))
	for _, t := range f.tasks {
		open[t.ID] = t
	}
	done := f.done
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
		in := model.WaitInput{Open: open, Done: done, Hooks: f.hooks, Skips: skips, Asked: asked, LaneHolders: f.laneHolders[t.Project],
			LaneSlots: cmp.Or(p.FixLaneSlots, model.DefaultFixLaneSlots), Paused: p.Paused,
			Slots: p.SlotsUsed, MaxParallel: p.MaxParallel, ActiveLimit: cmp.Or(p.MaxActivePRs, model.DefaultMaxActivePRs)}
		w, waits := model.WaitingOf(t, in)
		if waits {
			snap.Tasks[i].Waiting = &wire.Waiting{Kind: string(w.Kind), WaitKind: string(w.Class), Short: w.Short, Text: w.Text, Root: string(w.Root)}
		}
		if !openAfterOf(t, done, f.hooks) {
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

// laneHoldersOf is the recorded fix lane occupants of each project that hold their slot: open, not parked, and not
// gating behind a hold that stops their merge, as the scheduler reads them (SCENARIOS FX-4).
func laneHoldersOf(occupants map[string][]model.TaskID, tasks []model.Task, holds []model.Hold) map[string][]model.TaskID {
	byID := make(map[model.TaskID]model.Task, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
	}
	out := map[string][]model.TaskID{}
	for project, ids := range occupants {
		for _, id := range ids {
			t, ok := byID[id]
			if !ok || model.LeavesLane(t.State) {
				continue
			}
			held := t.State == model.TaskGating && mergeHeld(holds, project, id, t.PR)
			if model.ClassOf(t.State, held, false) != model.ClassParked {
				out[project] = append(out[project], id)
			}
		}
	}
	return out
}

// openAfterOf is true while a task t waits for is not done, or at the verified level not yet verified.
func openAfterOf(t model.Task, done map[model.TaskID]bool, hooks map[model.TaskID]model.HookOutcome) bool {
	for _, id := range t.After {
		if !done[id] || (t.NeedsVerified(id) && hooks[id] != model.HookPassed) {
			return true
		}
	}
	return false
}

// readLaneFacts reads the fix lane's facts of the snapshot: the newest fix_blocked and fix_admitted of the open tasks
// and the recorded lane occupants (SCENARIOS WD-27, FX-4).
func readLaneFacts(ctx context.Context, src Source, ids []model.TaskID, f *snapFacts) error {
	var err error
	if f.fixBlocked, err = src.LatestEventsOf(ctx, model.EventFixBlocked, ids); err != nil {
		return fmt.Errorf("read the fix_blocked events of the open tasks: %w", err)
	}
	if f.fixAdmitted, err = src.LatestEventsOf(ctx, model.EventFixAdmitted, ids); err != nil {
		return fmt.Errorf("read the fix_admitted events of the open tasks: %w", err)
	}
	if f.laneOccupants, err = src.LaneOccupantsByProject(ctx, model.LaneFix); err != nil {
		return fmt.Errorf("read the fix lane occupants: %w", err)
	}
	if f.stacks, err = src.StacksOf(ctx, ids); err != nil {
		return fmt.Errorf("read the stacks of the open tasks: %w", err)
	}
	return nil
}
