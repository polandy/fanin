package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

// dispatchByOffer is dispatch while the load can hold a start (docs/dev/spec/placement.md, Order of the waiters): one
// start at a time goes to the project whose offer comes first, the fix lane, then rank top, then rank normal, each by
// longest waiting. A project that starts nothing is not asked again in this pass, so a normal project takes the slot
// that no top-ranked task can use.
func (s *Admission) dispatchByOffer(ctx context.Context, todo []config.Project) error {
	defer func() { s.turn = fillTurn{} }()
	for len(todo) > 0 {
		order, err := s.offerOrder(ctx, todo)
		if err != nil {
			return err
		}
		todo = nil
		for i, o := range order {
			s.turn = fillTurn{limit: 1, first: o.task}
			started, err := s.fillOne(ctx, o.project)
			if err != nil {
				return err
			}
			if started {
				for _, rest := range order[i:] {
					todo = append(todo, rest.project)
				}
				break
			}
		}
	}
	return nil
}

// done reports whether the fill used up its turn.
func (t fillTurn) done() bool { return t.limit > 0 && t.started >= t.limit }

// startCounted is startPicked for fill, counting a start in the turn.
func (s *Admission) startCounted(ctx context.Context, p config.Project, task model.Task, slot int, taken []string,
	note string) error {
	started, err := s.startPicked(ctx, p, task, slot, taken, note)
	if started {
		s.turn.started++
	}
	return err
}

// offer is the task a project offers for a host's slot; empty for a project without a ready task.
type offer struct {
	project config.Project
	task    model.TaskID
}

// offerOrder is projects in the order of their offers; those without a ready task follow in their own order.
func (s *Admission) offerOrder(ctx context.Context, projects []config.Project) ([]offer, error) {
	var offers []hostload.Waiter
	byName := map[string]config.Project{}
	var rest []offer
	for _, p := range projects {
		w, ok, err := s.offerOf(ctx, p)
		if err != nil {
			s.host.holdProject(ctx, p.Name, s.logFor(p.Name, "", ""), err)
			continue
		}
		if !ok {
			rest = append(rest, offer{project: p})
			continue
		}
		offers, byName[p.Name] = append(offers, w), p
	}
	out := make([]offer, 0, len(projects))
	for _, w := range hostload.Offers(offers) {
		out = append(out, offer{project: byName[w.Project], task: model.TaskID(w.Task)})
	}
	return append(out, rest...), ctx.Err()
}

// offerOf is the task p offers for a host's free slot: its ready fix-lane task, else the one its pick order puts
// first; ok is false without a ready task.
func (s *Admission) offerOf(ctx context.Context, p config.Project) (hostload.Waiter, bool, error) {
	if s.host.errHeld(p.Name) {
		return hostload.Waiter{}, false, nil
	}
	v, err := s.host.view(ctx, p)
	if err != nil {
		return hostload.Waiter{}, false, err
	}
	ready, err := s.startable(ctx, p, v)
	if err != nil || len(ready) == 0 {
		return hostload.Waiter{}, false, err
	}
	open, err := s.openPRsOf(ctx, p, v)
	if err != nil {
		return hostload.Waiter{}, false, err
	}
	fixes := fixLaneOf(v.tasks)
	sortPickOrder(ready, s.host.overlapping(ctx, p, ready, open, fixes))
	waiters := make([]hostload.Waiter, len(ready))
	for i, t := range ready {
		waiters[i] = hostload.Waiter{Project: p.Name, Task: string(t.ID), Rank: p.Rank, FixLane: fixes[t.ID], Since: t.StateSince}
	}
	return hostload.Offers(waiters)[0], true, nil
}
