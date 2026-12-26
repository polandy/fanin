package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// pileUps returns why each queued task waits: behind its project's active PR or at its parked ceiling (SCENARIOS CH-8),
// and with withHolds behind a hold that stops dispatch (SCENARIOS UI-R15). An undriven task's PR is parked (WD-30).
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
			Parked: cmp.Or(p.MaxParkedPRs, model.DefaultMaxParkedPRs), Serial: p.Serial,
			Disjoint:   p.Serial && p.SerialParallel == wire.SerialParallelDisjoint,
			Optimistic: p.Serial && p.SerialParallel == wire.SerialParallelOptimistic, Slots: p.MaxParallel,
			Overlap: scope.PathsOverlapExcept(p.SharedPaths)}
		if p.Serial && p.SerialParallel == wire.SerialParallelLanes {
			l := limits[p.Name]
			l.Lanes, l.DefaultLane = p.Lanes, p.DefaultLane
			limits[p.Name] = l
		}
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

// readParkFacts reads what decides whether a parked task waits on the owner (SCENARIOS CH-77).
func readParkFacts(ctx context.Context, src Source, ids []model.TaskID, f *snapFacts) error {
	var err error
	if f.states, err = src.LatestEventsOf(ctx, model.EventTaskState, ids); err != nil {
		return fmt.Errorf("read the newest states of the open tasks: %w", err)
	}
	if f.suspects, err = src.SuspectWaitsOf(ctx, ids); err != nil {
		return fmt.Errorf("read the suspect waits of the open tasks: %w", err)
	}
	return nil
}

// goEventsUnread is logged when the go events a holder's owner wait reads cannot be read; every holder keeps its place.
const goEventsUnread = "api: read the go events of the open tasks; every holder keeps its place"

// goFacts are the newest go_carried, go_ended and task_resumed event of each open task (SCENARIOS MG-43, CH-110).
type goFacts struct {
	carried, ended, resumed map[model.TaskID]model.Event
}

// markOwnerWaits sets the unpark trigger and AwaitsOwner of the holders of each serial_parallel project in open, by
// the scheduler's rule. A malformed verdict or unreadable go events are logged and keep the holder's place
// (SCENARIOS CH-77, CH-110).
func (s *Server) markOwnerWaits(ctx context.Context, f snapFacts, open map[string][]model.OpenPR,
	info []wire.ProjectInfo) {
	tasks := map[model.TaskID]model.Task{}
	ids := make([]model.TaskID, 0, len(f.tasks))
	for _, t := range f.tasks {
		tasks[t.ID] = t
		ids = append(ids, t.ID)
	}
	var g goFacts
	var err error
	if g.carried, err = s.Source().LatestEventsOf(ctx, model.EventGoCarried, ids); err == nil {
		g.ended, err = s.Source().LatestEventsOf(ctx, model.EventGoEnded, ids)
	}
	if err == nil {
		g.resumed, err = s.Source().LatestEventsOf(ctx, model.EventTaskResumed, ids)
	}
	if err != nil {
		s.Logger().WarnContext(ctx, goEventsUnread, "err", err)
		return
	}
	undriven := undrivenIDs(f)
	for _, p := range info {
		if !p.Serial || p.SerialParallel == "" {
			continue
		}
		for i, o := range open[p.Name] {
			t := tasks[o.Task]
			w, ok := ownerWaitOf(f, g, t, o, undriven)
			if !ok {
				continue
			}
			awaits, err := model.AwaitsOwner(w)
			if err != nil {
				s.logUnparsed(ctx, f.verdicts[t.ID], err)
			}
			open[p.Name][i].Unpark, open[p.Name][i].AwaitsOwner = w.Unpark, awaits
		}
	}
}

// ownerWaitOf is what model.AwaitsOwner reads of holder t with open PR o; false for a task that cannot wait on the
// owner, such as a gating one behind a merge hold or without a driver (SCENARIOS CH-110).
func ownerWaitOf(f snapFacts, g goFacts, t model.Task, o model.OpenPR, undriven map[model.TaskID]bool) (model.OwnerWait,
	bool) {
	if !model.OwnerWaitState(t.State) || t.State == model.TaskGating &&
		(undriven[t.ID] || mergeHeld(f.holds, t.Project, t.ID, o.PR)) {
		return model.OwnerWait{}, false
	}
	w := model.OwnerWait{State: t.State, LastState: f.states[t.ID], Verdict: f.verdicts[t.ID], Go: f.goes[t.ID],
		Carried: g.carried[t.ID], Ended: g.ended[t.ID],
		Resumed: g.resumed[t.ID]}
	if t.State != model.TaskGating {
		w.Unpark = model.UnparkOf(false, undriven[t.ID], f.suspects[t.ID])
	}
	if i := slices.IndexFunc(f.questions, func(q model.OwnerQuestion) bool {
		return q.TaskID == t.ID && q.Kind == model.QuestionGated
	}); i >= 0 {
		w.GoAsked, w.GoHead = true, f.questions[i].Head
	}
	return w, true
}

// The owner steps of a board entry (SCENARIOS BR-19).
const (
	// goStep is the go a gating holder waits for and goForHead names its head.
	goStep    = "give the go"
	goForHead = " for head "
	// guardedStep follows the go of a red guarded-path verdict.
	guardedStep = ": the PR changes a guarded path"
	// answerStep precedes the id of the open go question of a verdict that is not ready.
	answerStep = "answer question "
)

// ownerStep says whether the owner is next for a gating task, and what the owner does; question is the go question
// to answer.
type ownerStep struct {
	awaits           bool
	reason, question string
}

// ownerStepOf asks model.AwaitsOwner about gating task t from its events and its open gated question asked. A ready
// verdict newer than its newest go, given or carried, that names no head is the owner's again (SCENARIOS UI-7). An
// unreadable question or verdict is an error that names the task (SCENARIOS BR-19, CH-110).
func ownerStepOf(ctx context.Context, src Source, t wire.Task, events []model.Event, asked string) (ownerStep, error) {
	if t.State != string(model.TaskGating) {
		return ownerStep{}, nil
	}
	w := gatingOwnerWait(events)
	if asked != "" {
		qs, err := src.TaskQuestions(ctx, model.TaskID(t.ID))
		if err != nil {
			return ownerStep{}, fmt.Errorf("read the questions of task %q: %w", t.ID, err)
		}
		for _, q := range qs {
			if q.ID == asked {
				w.GoAsked, w.GoHead = true, q.Head
			}
		}
	}
	awaits, err := model.AwaitsOwner(w)
	var v model.GateVerdict
	if err == nil && w.Verdict.Seq != 0 {
		v, err = model.GateVerdictOf(w.Verdict)
	}
	if err != nil {
		return ownerStep{}, fmt.Errorf("read whether task %q waits for the owner: %w", t.ID, err)
	}
	g := w.Go
	if w.Carried.Seq > g.Seq {
		g = w.Carried
	}
	again := v.Ready && g.Seq < w.Verdict.Seq && g.Attrs[model.AttrHead] == ""
	if !awaits && !again {
		return ownerStep{}, nil
	}
	if v.State == model.VerdictGreen && !v.Ready {
		return ownerStep{awaits: true, reason: answerStep + asked, question: asked}, nil
	}
	step := ownerStep{awaits: true, reason: goStep}
	if v.Head != "" {
		step.reason += goForHead + v.Head
	}
	if v.State == model.VerdictRed {
		step.reason += guardedStep
	}
	return step, nil
}

// gatingOwnerWait is what model.AwaitsOwner reads of a gating task's events: the newest of each kind.
func gatingOwnerWait(events []model.Event) model.OwnerWait {
	w := model.OwnerWait{State: model.TaskGating}
	newest := map[model.EventType]*model.Event{model.EventGateVerdict: &w.Verdict, model.EventOwnerGo: &w.Go,
		model.EventGoCarried: &w.Carried, model.EventGoEnded: &w.Ended, model.EventTaskResumed: &w.Resumed}
	for _, e := range events {
		if at, ok := newest[e.Type]; ok && e.Seq >= at.Seq {
			*at = e
		}
	}
	return w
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
			o.Paths, o.Lane, o.FixLane, o.Queued = t.AllowedPaths, t.Lane, t.FixLane, t.State == model.TaskQueued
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

// undrivenOf is the open undriven episode of task id, nil for none (SCENARIOS WD-30).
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

// doneWaits is the ids of the done tasks the open ones wait on: those of the window, and by one read the older ones;
// it also returns the hook outcomes of those a verified edge names.
func (s *Server) doneWaits(ctx context.Context, f snapFacts) (map[model.TaskID]bool, map[model.TaskID]model.HookOutcome, error) {
	out := make(map[model.TaskID]bool, len(f.done))
	for _, t := range f.done {
		out[t.ID] = true
	}
	var missing []model.TaskID
	for _, t := range f.tasks {
		for _, id := range t.After {
			if !out[id] {
				missing = append(missing, id)
			}
		}
	}
	older, err := s.Source().DoneIDsOf(ctx, missing)
	if err != nil {
		return nil, nil, fmt.Errorf("read which waits are done: %w", err)
	}
	for id := range older {
		out[id] = true
	}
	hooks, err := s.hookOutcomes(ctx, verifiedDone(f.tasks, out))
	return out, hooks, err
}

// errNoRepairer is an owner channel that cannot repair an undriven task; a build error, never a verdict.
var errNoRepairer = errors.New("api: the owner channel has no RepairUndriven; build api.Config with internal/owner")

// UndrivenRepairer runs the repair an undriven task names (SCENARIOS WD-31).
type UndrivenRepairer interface {
	RepairUndriven(ctx context.Context, task model.TaskID) (model.UndrivenRepair, error)
}
