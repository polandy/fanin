package api

import (
	"cmp"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// pileUps returns why each queued task waits: behind its project's active PR or at its parked ceiling (SCENARIOS CH-8),
// and with withHolds behind a hold that stops dispatch (SCENARIOS UI-R15). An undriven task's PR is parked (WD-29).
func pileUps(tasks []model.Task, holds []model.Hold, open map[string][]model.OpenPR, undriven map[model.TaskID]bool,
	info []wire.ProjectInfo, withHolds bool) map[string]model.Skip {
	fixes := map[model.TaskID]bool{}
	state := map[model.TaskID]model.Task{}
	for _, t := range tasks {
		state[t.ID] = t
		fixes[t.ID] = t.FixLane
	}
	limits := map[string]model.Limits{}
	for _, p := range info {
		limits[p.Name] = model.Limits{Active: cmp.Or(p.MaxActivePRs, model.DefaultMaxActivePRs),
			Parked: cmp.Or(p.MaxParkedPRs, model.DefaultMaxParkedPRs), Serial: p.Serial}
	}
	classified := classify(tasks, holds, open, undriven)
	out := map[string]model.Skip{}
	for _, t := range tasks {
		if t.State != model.TaskQueued {
			continue
		}
		lim, ok := limits[t.Project]
		if !ok {
			lim = model.Limits{Active: model.DefaultMaxActivePRs, Parked: model.DefaultMaxParkedPRs}
		}
		in := model.LivenessInput{Ready: []model.Task{t}, Open: classified[t.Project], Limits: lim, FixLane: fixes,
			Tasks: tasks, Asked: true}
		for _, h := range holds {
			if withHolds && h.Project == t.Project {
				in.Holds = append(in.Holds, h)
			}
		}
		if sk := model.Evaluate(in).Skips; len(sk) > 0 {
			out[string(t.ID)] = sk[0]
		}
	}
	return out
}

// serialOpen is the open PRs of each project plus, for a serial project, its PR-less holders (SCENARIOS CH-58).
func serialOpen(idx taskIndex, info []wire.ProjectInfo) map[string][]model.OpenPR {
	out := make(map[string][]model.OpenPR, len(idx.open))
	for p, prs := range idx.open {
		out[p] = prs
	}
	for _, p := range info {
		if p.Serial {
			out[p.Name] = append(slices.Clone(out[p.Name]), idx.holding[p.Name]...)
		}
	}
	return out
}

// classify gives each open PR the class of its task (SCENARIOS CH-8).
func classify(tasks []model.Task, holds []model.Hold, open map[string][]model.OpenPR,
	undriven map[model.TaskID]bool) map[string][]model.OpenPR {
	state := map[model.TaskID]model.Task{}
	for _, t := range tasks {
		state[t.ID] = t
	}
	out := map[string][]model.OpenPR{}
	for project, prs := range open {
		for _, o := range prs {
			t := state[o.Task]
			o.Class = model.ClassOf(t.State, t.State == model.TaskGating && mergeHeld(holds, project, t.ID, o.PR),
				undriven[t.ID])
			out[project] = append(out[project], o)
		}
	}
	return out
}

// mergeHeld reports whether an active hold of project stops the merge of task, whose PR is pr (model.Hold.StopsMerge).
func mergeHeld(holds []model.Hold, project string, task model.TaskID, pr int) bool {
	return slices.ContainsFunc(holds, func(h model.Hold) bool {
		return h.Project == project && h.StopsMerge(task, pr)
	})
}

// undrivenOf is the open undriven episode of task id, nil for none (SCENARIOS WD-29).
func undrivenOf(f snapFacts, id model.TaskID) *wire.Undriven {
	u, ok := f.undriven[id]
	d, dok := f.driven[id]
	if !model.UndrivenOpen(u, ok, d, dok) {
		return nil
	}
	return &wire.Undriven{Since: u.At, Repair: u.Attrs[model.AttrRepair], Detail: u.Detail}
}

// undrivenIDs are the open tasks with an open undriven episode.
func undrivenIDs(f snapFacts) map[model.TaskID]bool {
	out := map[model.TaskID]bool{}
	for id := range f.undriven {
		if undrivenOf(f, id) != nil {
			out[id] = true
		}
	}
	return out
}
