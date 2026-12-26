package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// awaitsOwner reads what model.AwaitsOwner needs about holder t of class of a serial_parallel project; a gating
// holder behind a merge hold waits on the hold. An unreadable answer is an error, never "not green" (SCENARIOS CH-77,
// CH-110).
func (s *Admission) awaitsOwner(ctx context.Context, p config.Project, t model.Task, class model.PRClass,
	unpark model.Unpark) (bool, error) {
	if !limits(p).Parallel() || !model.OwnerWaitState(t.State) || t.State == model.TaskGating && class != model.ClassActive {
		return false, nil
	}
	ids := []model.TaskID{t.ID}
	qs, err := s.d.Store.OpenTaskQuestions(ctx, t.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the open questions of %s: %w", t.ID, err)
	}
	w := model.OwnerWait{State: t.State, Unpark: unpark}
	if i := slices.IndexFunc(qs, func(q model.OwnerQuestion) bool { return q.Kind == model.QuestionGated }); i >= 0 {
		w.GoAsked, w.GoHead = true, qs[i].Head
	}
	states, err := s.d.Store.LatestEventsOf(ctx, model.EventTaskState, ids)
	if err != nil {
		return false, fmt.Errorf("sched: read the newest state of %s: %w", t.ID, err)
	}
	verdicts, err := s.d.Store.LatestVerdictsOf(ctx, ids)
	if err != nil {
		return false, fmt.Errorf("sched: read the gate verdict of %s: %w", t.ID, err)
	}
	gos := map[model.EventType]map[model.TaskID]model.Event{}
	for _, typ := range []model.EventType{model.EventOwnerGo, model.EventGoCarried, model.EventGoEnded,
		model.EventTaskResumed} {
		if gos[typ], err = s.d.Store.LatestEventsOf(ctx, typ, ids); err != nil {
			return false, fmt.Errorf("sched: read the newest %s of %s: %w", typ, t.ID, err)
		}
	}
	w.LastState, w.Verdict = states[t.ID], verdicts[t.ID]
	w.Go, w.Carried, w.Ended = gos[model.EventOwnerGo][t.ID], gos[model.EventGoCarried][t.ID], gos[model.EventGoEnded][t.ID]
	w.Resumed = gos[model.EventTaskResumed][t.ID]
	waits, err := model.AwaitsOwner(w)
	if err != nil {
		return false, fmt.Errorf("sched: read whether %s waits on the owner: %w", t.ID, err)
	}
	return waits, nil
}
