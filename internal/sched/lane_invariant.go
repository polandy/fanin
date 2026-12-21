package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// InvariantNotePrefix starts the owner note of a scheduler invariant violation (SCENARIOS FX-5, FX-6).
const InvariantNotePrefix = "scheduler invariant violated"

// invariantNoteState is the notify state of an open violation; a queue sends each key and state once.
const invariantNoteState = "open"

// violation is one broken scheduler invariant: a wait cycle or a stale lane occupant.
type violation struct {
	kind model.InvariantKind
	// task carries the event: the stale occupant, or the cycle's first task.
	task model.TaskID
	// tasks are the cycle, or the occupant and the tasks that wait on it.
	tasks []model.TaskID
	text  string
}

// key names the violation, so the owner hears of it once while it stands.
func (v violation) key() string {
	ids := make([]string, len(v.tasks))
	for i, id := range v.tasks {
		ids[i] = string(id)
	}
	return string(v.kind) + ":" + strings.Join(ids, ",")
}

// checkInvariants checks p's waits-for graph after its fill and reports whether it freed a stale lane slot
// (SCENARIOS FX-5, FX-6).
func (s *Scheduler) checkInvariants(ctx context.Context, p config.Project) (bool, error) {
	return s.invariants(ctx, p)
}

// invariants finds p's violations, frees the slot of each stale occupant and records and notes each new violation
// once; it reports whether it freed a slot. An unreadable store is an error, never a verdict.
func (s *Admission) invariants(ctx context.Context, p config.Project) (bool, error) {
	found, err := s.violationsOf(ctx, p)
	if err != nil {
		return false, err
	}
	seen := s.violated[p.Name]
	if seen == nil {
		seen = map[string]bool{}
		s.violated[p.Name] = seen
	}
	current := map[string]bool{}
	healed := false
	for _, v := range found {
		key := v.key()
		current[key] = true
		if err := s.recordViolation(ctx, p, v, !seen[key]); err != nil {
			return false, err
		}
		healed = healed || v.kind == model.InvariantStaleOccupant
		if !seen[key] {
			s.noteViolation(ctx, p, v)
		}
	}
	s.violated[p.Name] = current
	return healed, nil
}

// recordViolation frees a stale occupant's slot and, for a new violation, appends sched_invariant_violated in the
// same transaction.
func (s *Admission) recordViolation(ctx context.Context, p config.Project, v violation, fresh bool) error {
	if !fresh && v.kind != model.InvariantStaleOccupant {
		return nil
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if v.kind == model.InvariantStaleOccupant {
			if _, err := tx.ReleaseLaneSlot(ctx, v.task); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventSchedInvariantViolated, Project: p.Name,
			TaskID: v.task, Detail: v.text, Attrs: model.Attrs{model.AttrKind: string(v.kind)}})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the invariant violation %s of %s: %w", v.kind, p.Name, err)
	}
	s.logFor(p.Name, v.task, "").WarnContext(ctx, "sched: invariant violated", "kind", string(v.kind), "detail", v.text)
	return nil
}

// noteViolation tells the owner of a new violation; a failed note is logged, the heal stands.
func (s *Admission) noteViolation(ctx context.Context, p config.Project, v violation) {
	n := notify.Note{Project: p.Name, TaskID: v.task, Text: InvariantNotePrefix + ": " + v.text,
		Key: "sched_invariant:" + p.Name + ":" + v.key(), State: invariantNoteState}
	if err := s.d.Notify.Notify(ctx, n); err != nil {
		s.logFor(p.Name, v.task, "").ErrorContext(ctx, "sched: invariant note failed", "err", err)
	}
}

// violationsOf builds p's waits-for graph from the fix lane's slots, the after edges and the holds, and returns its
// stale occupants and its first cycle.
func (s *Admission) violationsOf(ctx context.Context, p config.Project) ([]violation, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return nil, err
	}
	open := map[model.TaskID]model.Task{}
	for _, t := range v.tasks {
		if !t.State.Terminal() {
			open[t.ID] = t
		}
	}
	g := model.WaitsFor{}
	holders, waiters, err := s.laneWaits(ctx, p, v, g)
	if err != nil {
		return nil, err
	}
	afterWaits(v.tasks, open, g)
	if err := s.holdWaits(ctx, p, v, open, g); err != nil {
		return nil, err
	}
	out := staleOccupants(holders, waiters, open, v.runs, s.picking)
	if c := g.Cycle(); c != nil {
		out = append(out, violation{kind: model.InvariantWaitCycle, task: c[0], tasks: c,
			text: "wait cycle: " + joinIDs(append(slices.Clone(c), c[0]), " -> ")})
	}
	return out, nil
}

// laneWaits adds an edge from each ready lane task the full lane keeps back to each lane holder, and returns the
// holders and those waiters.
func (s *Admission) laneWaits(ctx context.Context, p config.Project, v projectView, g model.WaitsFor) (holders,
	waiters []model.TaskID, err error) {
	fixes := fixLaneOf(v.tasks)
	if holders, err = s.laneHolders(ctx, p, fixes, ""); err != nil || len(holders) == 0 {
		return holders, nil, err
	}
	ready, err := s.d.Store.ReadyOf(ctx, v.tasks)
	if err != nil {
		return nil, nil, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	busy, err := s.laneBusyCheck(ctx, p, fixes)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range ready {
		if _, ok := s.picking[t.ID]; ok || !fixes[t.ID] || slices.Contains(holders, t.ID) {
			continue
		}
		full, err := busy(ctx, t.ID)
		if err != nil {
			return nil, nil, err
		}
		if !full {
			continue
		}
		waiters = append(waiters, t.ID)
		for _, h := range holders {
			g.Add(t.ID, h)
		}
	}
	return holders, waiters, nil
}

// afterWaits adds an edge from each queued task to each open task of its after.
func afterWaits(tasks []model.Task, open map[model.TaskID]model.Task, g model.WaitsFor) {
	for _, t := range tasks {
		if t.State != model.TaskQueued {
			continue
		}
		for _, a := range t.After {
			if _, ok := open[a]; ok {
				g.Add(t.ID, a)
			}
		}
	}
}

// staleOccupants is a violation for each lane holder that nothing drives while waiters wait on the lane.
func staleOccupants(holders, waiters []model.TaskID, open map[model.TaskID]model.Task,
	runs map[model.TaskID][]model.Run, picking map[model.TaskID]reservation) []violation {
	if len(waiters) == 0 {
		return nil
	}
	var out []violation
	for _, id := range holders {
		if !stale(open[id], runs[id], picking) {
			continue
		}
		out = append(out, violation{kind: model.InvariantStaleOccupant, task: id,
			tasks: append([]model.TaskID{id}, waiters...),
			text: fmt.Sprintf("fix lane occupant %s has no active run while %s wait on it; its slot is freed",
				id, joinIDs(waiters, ", "))})
	}
	return out
}

// holdWaits adds an edge from each ready task a hold keeps back to the hold's open fix task.
func (s *Admission) holdWaits(ctx context.Context, p config.Project, v projectView, open map[model.TaskID]model.Task,
	g model.WaitsFor) error {
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	if !slices.ContainsFunc(holds, func(h model.Hold) bool { return h.FixTask != "" }) {
		return nil
	}
	ready, err := s.d.Store.ReadyOf(ctx, v.tasks)
	if err != nil {
		return fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	for _, t := range ready {
		h, held, err := s.dispatchHold(ctx, p, t)
		if err != nil {
			return fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
		}
		if _, ok := open[h.FixTask]; held && ok {
			g.Add(t.ID, h.FixTask)
		}
	}
	return nil
}

// stale is true for a lane occupant that is queued with no live run and no picker: nothing drives it, yet it keeps
// the slot.
func stale(t model.Task, runs []model.Run, picking map[model.TaskID]reservation) bool {
	if _, ok := picking[t.ID]; ok || t.State != model.TaskQueued {
		return false
	}
	return !slices.ContainsFunc(runs, func(r model.Run) bool { return !r.State.Terminal() })
}

// joinIDs joins ids with sep.
func joinIDs(ids []model.TaskID, sep string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return strings.Join(out, sep)
}
