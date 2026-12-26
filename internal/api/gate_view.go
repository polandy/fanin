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

// gateLine is what the store holds of the gates and the merge lines.
type gateLine struct {
	// gates is the stored gate record of each open task that has one (SCENARIOS GH-84).
	gates map[model.TaskID]model.GateRecord
	// turns are the stored merge lines of every project (SCENARIOS MG-48).
	turns []model.MergeTurn
}

// readGateFacts reads the stored gate records of the open tasks ids and the merge lines into f.
func readGateFacts(ctx context.Context, src Source, ids []model.TaskID, f *snapFacts) (err error) {
	if f.gates, err = src.GateRecordsOf(ctx, ids); err != nil {
		return fmt.Errorf("read the gate records of the open tasks: %w", err)
	}
	if f.turns, err = src.MergeTurns(ctx); err != nil {
		return fmt.Errorf("read the merge lines of the open tasks: %w", err)
	}
	return nil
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
	setTurns(entries, snap.Leases, f.turns)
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

// setTurns gives each entry its merge turn: the task that holds its project's merge lease merges, behind it stand the
// tasks of the stored merge line in its order, then the green tasks not in it yet by the start of their phase
// (SCENARIOS MG-48).
func setTurns(entries []*gateEntry, leases []wire.Lease, turns []model.MergeTurn) {
	merging := map[string]wire.Lease{}
	for _, l := range leases {
		if l.Kind == string(model.LeaseMerge) {
			merging[l.Project] = l
		}
	}
	byProject := map[string][]*gateEntry{}
	for _, e := range entries {
		if l, ok := merging[e.task.Project]; ok && l.TaskID == e.task.ID {
			e.facts.Turn, e.facts.TurnSince = model.GateTurnMerging, l.TakenAt
			continue
		}
		byProject[e.task.Project] = append(byProject[e.task.Project], e)
	}
	for project, es := range byProject {
		line := storedLine(es, model.MergeLineOf(turns, project))
		l, ok := merging[project]
		lineUp(append(line, greenRest(es, line, turns)...), l.TaskID, ok)
	}
}

// storedLine is the entries of one project that stand in its merge line, in line order, each since it took the turn or
// entered.
func storedLine(entries []*gateEntry, line model.MergeLine) []*gateEntry {
	var out []*gateEntry
	for _, t := range line {
		i := slices.IndexFunc(entries, func(e *gateEntry) bool { return e.task.ID == string(t.TaskID) })
		if i < 0 {
			continue
		}
		e := entries[i]
		e.facts.TurnSince = t.EnteredAt
		if t.HasTurn() {
			e.facts.TurnSince = t.Since
		}
		out = append(out, e)
	}
	return out
}

// greenRest is the entries with nothing else to wait on that are not in line, by the start of their phase; a task
// parked in turns has no place.
func greenRest(entries, line []*gateEntry, turns []model.MergeTurn) []*gateEntry {
	var out []*gateEntry
	for _, e := range entries {
		parked := slices.ContainsFunc(turns, func(t model.MergeTurn) bool { return t.Parked && string(t.TaskID) == e.task.ID })
		if !parked && !slices.Contains(line, e) && gate.PhaseOf(e.facts) == model.GatePhaseMerging {
			e.facts.TurnSince = e.facts.ReadSince
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b *gateEntry) int {
		return cmp.Or(a.facts.ReadSince.Compare(b.facts.ReadSince), cmp.Compare(a.task.ID, b.task.ID))
	})
	return out
}

// lineUp gives each entry of one project's ordered merge line its place behind ahead, the task that holds the merge
// lease when merging is set.
func lineUp(line []*gateEntry, ahead string, merging bool) {
	pos := 1
	if merging {
		pos = 2
	}
	for _, e := range line {
		e.facts.Position = pos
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
