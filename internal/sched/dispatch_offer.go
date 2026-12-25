package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

// dispatch fills the free slots of every project a failed step does not hold, then checks its waits-for invariants
// (SCENARIOS FP-12, FX-5, FX-6).
func (s *Admission) dispatch(ctx context.Context) error {
	if _, limited := s.host.quotaUntil(); !limited {
		var err error
		if s.d.loadHolds() {
			err = s.dispatchByOffer(ctx, s.host.projectList())
		} else {
			for _, p := range s.host.projectList() {
				if _, err = s.fillOne(ctx, p); err != nil {
					break
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return s.host.checkLiveness(ctx)
}

// fillOne fills p unless a failed step holds it; a failure holds p and is an error only when ctx ended. It reports
// whether fill started a ready task.
func (s *Admission) fillOne(ctx context.Context, p config.Project) (bool, error) {
	if s.host.errHeld(p.Name) {
		return false, nil
	}
	before := s.turn.started
	if err := s.fillChecked(ctx, p); err != nil {
		if ctx.Err() != nil {
			return false, err
		}
		s.host.holdProject(ctx, p.Name, s.logFor(p.Name, "", ""), err)
	}
	return s.turn.started > before, nil
}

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

// offerOf is the task p offers for a host's free slot: of the ready tasks its fill could start now, the fix-lane one,
// else the one its pick order puts first; ok is false when it could start none.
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
	can, err := s.startsNow(ctx, p, open, fixes)
	if err != nil {
		return hostload.Waiter{}, false, err
	}
	var first *model.Task
	for i, t := range ready {
		ok, err := can(ctx, t)
		if err != nil {
			return hostload.Waiter{}, false, err
		}
		if !ok {
			continue
		}
		if first == nil {
			first = &ready[i]
		}
		if fixes[t.ID] {
			first = &ready[i]
			break
		}
	}
	if first == nil {
		return hostload.Waiter{}, false, nil
	}
	return hostload.Waiter{Project: p.Name, Task: string(first.ID), Rank: p.Rank, FixLane: fixes[first.ID],
		Since: first.StateSince}, true, nil
}

// startsNow is whether nextTask would start a ready task now: not backing off, admitted by the PR limits, its fix
// lane free and no hold keeping it back.
func (s *Admission) startsNow(ctx context.Context, p config.Project, open []model.OpenPR,
	fixes map[model.TaskID]bool) (func(context.Context, model.Task) (bool, error), error) {
	laneBusy, err := s.laneBusyCheck(ctx, p, fixes)
	if err != nil {
		return nil, err
	}
	backoff, err := s.host.backingOff(ctx, p.Name)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, t model.Task) (bool, error) {
		if backoff[t.ID] || !model.Admit(t, open, limits(p), fixes[t.ID]).Admit {
			return false, nil
		}
		if fixes[t.ID] {
			if busy, err := laneBusy(ctx, t.ID); err != nil || busy {
				return false, err
			}
		}
		held, err := s.heldBack(ctx, p, t, s.dispatchHold)
		return !held && err == nil, err
	}, nil
}
