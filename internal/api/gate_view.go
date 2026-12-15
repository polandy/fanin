package api

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// gateEntry is one gating task of the snapshot with what the daemon knows of its gate.
type gateEntry struct {
	task  *wire.Task
	facts gate.Facts
}

// setGates gives every gating task of snap its gate object: its stored gate reading with the undriven episode, the
// go, the open question, the holds and the merge line the snapshot already holds, so it runs after setStages. A
// project's CI history is read only for a task whose phase is CI runs (SCENARIOS GH-84, GH-85, GH-90).
func (s *Server) setGates(ctx context.Context, snap *wire.Snapshot, f snapFacts) error {
	now := s.Clock().Now()
	var entries []*gateEntry
	for i := range snap.Tasks {
		t := &snap.Tasks[i]
		if t.State != string(model.TaskGating) {
			continue
		}
		entries = append(entries, &gateEntry{task: t, facts: gateFacts(*t, f, snap.Questions, now)})
	}
	setTurns(entries, snap.Leases)
	usual := map[string]time.Duration{}
	for _, e := range entries {
		if gate.PhaseOf(e.facts) == model.GatePhaseCI {
			u, ok := usual[e.task.Project]
			if !ok {
				spans, err := s.Source().CIGreenSpans(ctx, e.task.Project, gate.UsualHeads)
				if err != nil {
					return fmt.Errorf("read the CI history of %s for the gate of %s: %w", e.task.Project, e.task.ID, err)
				}
				u = gate.Usual(spans)
				usual[e.task.Project] = u
			}
			e.facts.Usual = u
		}
		e.task.Gate = gateDTO(gate.ViewOf(e.facts), e.facts)
	}
	return nil
}

// gateFacts is what the snapshot knows of the gate of the gating task t.
func gateFacts(t wire.Task, f snapFacts, questions []wire.Question, now time.Time) gate.Facts {
	id := model.TaskID(t.ID)
	rec, ok := f.gates[id]
	facts := gate.Facts{PR: t.PR, Read: ok, Reading: rec.Reading, ReadPhase: rec.Phase, ReadSince: rec.Since,
		Turn: model.GateTurnNone, Now: now}
	if u := t.Undriven; u != nil {
		facts.Undriven, facts.UndrivenSince = cmp.Or(u.Detail, "no driver found"), u.Since
	}
	if g := t.GateVerdict; g != nil && g.Ready {
		facts.Go, facts.GoSince = true, g.At
	}
	if q := newestQuestion(questions, t.ID); q != nil {
		facts.Question, facts.GoSince = oneLine(q.Question), q.AskedAt
	}
	for _, h := range f.holds {
		if h.Project == t.Project && h.StopsMerge(id, t.PR) {
			facts.Held, facts.HeldSince = string(h.Kind)+" hold", h.CreatedAt
			if h.Reason != "" {
				facts.Held += " (" + oneLine(h.Reason) + ")"
			}
			break
		}
	}
	return facts
}

// setTurns gives each entry its merge turn: the task that holds its project's merge lease merges, the green tasks
// with nothing else to wait on line up behind it by the start of their phase.
func setTurns(entries []*gateEntry, leases []wire.Lease) {
	merging := map[string]wire.Lease{}
	for _, l := range leases {
		if l.Kind == string(model.LeaseMerge) {
			merging[l.Project] = l
		}
	}
	lines := map[string][]*gateEntry{}
	for _, e := range entries {
		if l, ok := merging[e.task.Project]; ok && l.TaskID == e.task.ID {
			e.facts.Turn, e.facts.TurnSince = model.GateTurnMerging, l.TakenAt
			continue
		}
		if gate.PhaseOf(e.facts) == model.GatePhaseMerging {
			lines[e.task.Project] = append(lines[e.task.Project], e)
		}
	}
	for project, line := range lines {
		l, ok := merging[project]
		lineUp(line, l.TaskID, ok)
	}
}

// lineUp orders one project's merge line by the start of each phase and gives each its place behind ahead, the task
// that holds the merge lease when merging is set.
func lineUp(line []*gateEntry, ahead string, merging bool) {
	slices.SortStableFunc(line, func(a, b *gateEntry) int {
		return cmp.Or(a.facts.ReadSince.Compare(b.facts.ReadSince), cmp.Compare(a.task.ID, b.task.ID))
	})
	pos := 1
	if merging {
		pos = 2
	}
	for _, e := range line {
		e.facts.TurnSince, e.facts.Position = e.facts.ReadSince, pos
		if ahead == "" {
			e.facts.Turn = model.GateTurnNext
		} else {
			e.facts.Turn, e.facts.Ahead = model.GateTurnQueued, ahead
		}
		ahead = e.task.ID
		pos++
	}
}

// gateDTO is the wire form of view v of f; a condition the gate has not read is unknown.
func gateDTO(v gate.View, f gate.Facts) *wire.Gate {
	r := f.Reading
	g := &wire.Gate{Phase: string(v.Phase), Word: v.Word, Sentence: v.Sentence, WaitsOn: v.WaitsOn, Since: v.Since,
		Head: r.Head,
		Base: wire.GateBase{State: string(cmp.Or(r.Base, model.GateBaseUnknown)), Behind: r.Behind},
		CI: wire.GateCI{State: string(cmp.Or(r.CI, model.GateCIUnknown)), Green: r.Green, Total: r.Total, Open: r.Open,
			Failed: r.Failed},
		Review: wire.GateReview{State: string(cmp.Or(r.Review, model.GateReviewUnknown))},
		Turn:   wire.GateTurn{State: string(f.Turn)}}
	if f.Turn == model.GateTurnQueued {
		g.Turn.Position, g.Turn.Ahead = f.Position, f.Ahead
	}
	if f.Usual > 0 {
		g.CI.UsualMinutes = gate.Minutes(f.Usual)
	}
	if !v.ETA.IsZero() {
		eta := v.ETA
		g.ETA = &eta
	}
	return g
}
