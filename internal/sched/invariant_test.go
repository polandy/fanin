package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// The progress violations the harness checks after every step (SCENARIOS WD-8).
const (
	violationUnwatched = "its live run is not observed"
	violationNoTimers  = "its working run lacks its stall or timeout timer"
	violationNoGate    = "its gate wait has nothing that reads the gate"
	violationUnasked   = "it is stopped without an owner question"
	violationNoRun     = "it holds a slot without a run"
	violationNoTask    = "an open question names no open task"
)

// checkProgress checks the progress invariant (WD-8) on the loop goroutine before it blocks, on settled steps only.
func (h *harness) checkProgress(ctx context.Context) {
	if h.unchecked.Load() || ctx.Err() != nil || !h.s.retryAt.IsZero() || len(h.s.errHold) > 0 {
		return
	}
	seq, err := h.st.LastEventSeq(ctx)
	if err != nil || seq != h.s.cursor {
		return
	}
	pr, err := h.s.readProgress(ctx)
	if err != nil {
		return
	}
	questions, err := h.st.OpenQuestions(ctx)
	if err != nil {
		return
	}
	fixes := map[model.TaskID]bool{}
	for _, p := range h.s.projects {
		holds, err := h.st.Holds(ctx, p.Name)
		if err != nil {
			return
		}
		for _, hd := range holds {
			fixes[hd.FixTask] = true
		}
	}
	if after, err := h.st.LastEventSeq(ctx); err != nil || after != seq {
		return
	}
	asked := map[model.TaskID]bool{}
	for _, q := range questions {
		asked[q.TaskID] = true
	}
	open := map[model.TaskID]bool{}
	for _, t := range pr.tasks {
		open[t.ID] = true
		if _, ok := h.s.project(t.Project); !ok {
			continue
		}
		for _, v := range h.violations(t, pr.runs[t.ID], pr, asked[t.ID]) {
			h.violated(fmt.Sprintf("task %s (%s): %s", t.ID, t.State, v))
		}
	}
	for _, q := range questions {
		if q.TaskID != "" && !open[q.TaskID] && !fixes[q.TaskID] {
			h.violated(fmt.Sprintf("question %s of task %s: %s", q.ID, q.TaskID, violationNoTask))
		}
	}
}

// violations lists what keeps task t from progress after a step.
func (h *harness) violations(t model.Task, runs []model.Run, pr progress, asked bool) []string {
	g := h.s.gapsOf(t, runs, pr.timers[t.ID], asked, pr.leased[t.ID])
	var out []string
	if g.unwatched {
		out = append(out, violationUnwatched)
	}
	if len(g.missing) > 0 {
		out = append(out, violationNoTimers)
	}
	if g.noGate {
		out = append(out, violationNoGate)
	}
	if g.unasked && h.s.d.Owner != nil && slices.Contains(stopStates, t.State) {
		out = append(out, violationUnasked)
	}
	if _, picking := h.s.picking[t.ID]; t.State == model.TaskRunning && g.run.ID == "" && !picking {
		out = append(out, violationNoRun)
	}
	return out
}

// violated fails the test once per distinct violation.
func (h *harness) violated(v string) {
	if h.seen[v] {
		return
	}
	h.seen[v] = true
	h.t.Errorf("progress invariant after a step at %s: %s", h.clk.Now().Format("15:04:05"), v)
}
