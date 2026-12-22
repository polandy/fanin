package api

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// readOpenTasks reads the open tasks and those of them the owner starts now (SCENARIOS OA-95).
func readOpenTasks(ctx context.Context, src Source) ([]model.Task, map[model.TaskID]bool, error) {
	tasks, err := src.OpenTasks(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read tasks: %w", err)
	}
	now, err := src.StartNowTasks(ctx, "")
	if err != nil {
		return nil, nil, fmt.Errorf("read the start now tasks: %w", err)
	}
	return tasks, now, nil
}

// taskSection lists the open tasks and their runs, without the task text, and indexes what they say about the rest.
func (s *Server) taskSection(ctx context.Context, snap *wire.Snapshot, f snapFacts) (taskIndex, error) {
	idx := taskIndex{projects: map[string]bool{}, used: map[string]int{}, live: map[string]bool{},
		unparsed: map[string]string{}, open: map[string][]model.OpenPR{}, holding: map[string][]model.OpenPR{},
		slots: map[string]int{}}
	for _, t := range f.tasks {
		dto := taskDTO(t)
		dto.Prompt = ""
		s.resolveAfter(ctx, t, &dto)
		if ev, ok := f.verdicts[t.ID]; ok && !s.staleVerdict(ev, f.gateStarts[t.ID]) {
			if reason := s.applyVerdict(ctx, t, &dto, ev); reason != "" {
				idx.unparsed[dto.ID] = reason
			}
		}
		s.withTaskPR(ctx, t, &dto)
		if ev, ok := f.triages[t.ID]; ok {
			dto.Triage = ev.Attrs[model.AttrTriageClass]
		}
		dto.Undriven, dto.Stack = undrivenOf(f, t.ID), stackOf(f, t.ID)
		dto.StartNow = f.startNow[t.ID]
		snap.Tasks = append(snap.Tasks, dto)
		idx.projects[t.Project] = true
		idx.live[string(t.ID)] = true
		runs := f.runs[t.ID]
		if o, ok := model.HeldPR(t, runs); ok {
			o.StackOn = f.stacks[t.ID].On
			idx.open[t.Project] = append(idx.open[t.Project], o)
		} else if o, ok := model.HeldOpen(t, runs, true); ok {
			idx.holding[t.Project] = append(idx.holding[t.Project], o)
		}
		snap.Tasks[len(snap.Tasks)-1].Editable = model.EditableState(t.State) && len(runs) == 0
		if n := len(runs); n > 0 && model.HoldsSlot(t, runs[n-1]) {
			idx.slots[t.Project]++
		}
		for _, run := range runs {
			rd := runDTO(run, t, s.cfg.Kinds)
			rd.Nudges = f.nudges[run.ID]
			if ev, ok := f.overBudget[t.ID]; ok && ev.RunID == run.ID {
				rd.Budget.OverBudget = ev.Attrs[model.AttrBudgetLevel]
				rd.Budget.TokenMedian, _ = strconv.ParseInt(ev.Attrs[model.AttrBudgetMedian], 10, 64)
			}
			snap.Runs = append(snap.Runs, rd)
			if !run.State.Terminal() {
				idx.live[string(run.ID)] = true
				if run.Worker.Host != "" {
					idx.used[run.Worker.Host]++
				}
			}
		}
	}
	return idx, nil
}

// stackOf is the active stack relation of task id; nil when it has none (SCENARIOS CH-89).
func stackOf(f snapFacts, id model.TaskID) *wire.Stack {
	st, ok := f.stacks[id]
	if !ok {
		return nil
	}
	return &wire.Stack{On: string(st.On), PR: st.PR, Synced: st.Synced, Behind: st.Behind(), Text: st.Text()}
}
