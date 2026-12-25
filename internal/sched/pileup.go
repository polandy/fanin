package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// openPRsOf is openPRs over a view read just before.
func (s *Admission) openPRsOf(ctx context.Context, p config.Project, v projectView) ([]model.OpenPR, error) {
	var open []model.OpenPR
	for _, t := range v.tasks {
		if t.State.Terminal() || t.State == model.TaskPostMerge {
			continue
		}
		o, ok := model.HeldOpen(t, v.runs[t.ID], p.Serial)
		if !ok {
			continue
		}
		var (
			hold model.Hold
			err  error
		)
		held := false
		if t.State == model.TaskGating {
			if hold, held, err = s.d.Store.MergeHold(ctx, p.Name, t.ID, o.PR); err != nil {
				return nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
			}
		}
		o.Paths, o.Lane, o.FixLane, o.Queued = t.AllowedPaths, t.Lane, t.FixLane, t.State == model.TaskQueued
		o.Ready, o.Priority = (t.State == model.TaskGating && !held) || reportedPR(t, v.runs[t.ID]), model.PriorityOrder(t.Priority)
		o.Class = model.ClassOf(t.State, held, s.host.undrivenFlagged(t.ID))
		if err = s.parkOpen(ctx, p, t, hold, held, &o); err != nil {
			return nil, err
		}
		if err := s.host.reserveParked(ctx, p, t, &o); err != nil {
			return nil, err
		}
		open = append(open, o)
	}
	return open, nil
}

// parkOpen sets the reason and the unpark trigger of a parked holder o of task t, then whether o waits on the owner
// and, for one with a PR, the files it reserves (SCENARIOS CH-38, CH-108).
func (s *Admission) parkOpen(ctx context.Context, p config.Project, t model.Task, hold model.Hold, held bool,
	o *model.OpenPR) (err error) {
	if o.Class == model.ClassParked {
		if o.Reason, o.Unpark, err = s.parkOf(ctx, t, hold, held); err != nil {
			return err
		}
	}
	if o.AwaitsOwner, err = s.awaitsOwner(ctx, p, t, o.Class, o.Unpark); err != nil || !o.AwaitsOwner || o.PR == 0 {
		return err
	}
	o.Files, o.FilesRead = s.host.reservedFiles(ctx, p, o.PR)
	return nil
}

// awaitsOwner reads what model.AwaitsOwner needs about holder t of class of a serial_parallel project; a gating
// holder behind a merge hold waits on the hold. An unreadable answer is an error, never "not green" (SCENARIOS CH-77,
// CH-106).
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
	w.LastState, w.Verdict = states[t.ID], verdicts[t.ID]
	waits, err := model.AwaitsOwner(w)
	if err != nil {
		return false, fmt.Errorf("sched: read whether %s waits on the owner: %w", t.ID, err)
	}
	return waits, nil
}

// reportedPR is true for a running task whose newest run recorded a done_pr, whether or not the loop has moved the
// run to reported yet.
func reportedPR(t model.Task, runs []model.Run) bool {
	if t.State != model.TaskRunning || len(runs) == 0 {
		return false
	}
	r := runs[len(runs)-1]
	return r.Result != nil && r.Result.Kind == model.ResultDonePR
}

// parkOf says why parked task t waits and what unparks it: a merge hold or a red base check until the hold is lifted,
// a suspect test until its fix merges, anything else the owner (SCENARIOS CH-38).
func (s *Admission) parkOf(ctx context.Context, t model.Task, hold model.Hold, held bool) (string, model.Unpark, error) {
	if held {
		return fmt.Sprintf("hold %s: %s", hold.ID, hold.Reason), model.UnparkHold, nil
	}
	if s.host.undrivenFlagged(t.ID) {
		return UndrivenParkReason, model.UnparkOwner, nil
	}
	tests, err := s.d.Store.TaskSuspectWaits(ctx, t.ID)
	if err != nil {
		return "", "", fmt.Errorf("sched: read the suspect waits of %s: %w", t.ID, err)
	}
	switch unpark := model.UnparkOf(false, false, tests); unpark {
	case model.UnparkHold:
		return "red only on the base: " + strings.Join(tests, ", "), unpark, nil
	case model.UnparkFix:
		return "red outside the diff: " + strings.Join(tests, ", "), unpark, nil
	default:
		return string(t.State), unpark, nil
	}
}

// limits are the project's PR limits, with the serial_parallel rule of a serial project (SCENARIOS CH-60, CH-64,
// CH-91).
func limits(p config.Project) model.Limits {
	l := model.Limits{Active: p.MaxActivePRs, Parked: p.MaxParkedPRs, Serial: p.Serial,
		Disjoint:   p.Serial && p.SerialParallel == config.SerialParallelDisjoint,
		Optimistic: p.Serial && p.SerialParallel == config.SerialParallelOptimistic,
		Slots:      p.MaxParallel, Overlap: scope.PathsOverlapExcept(p.ScopeSharedPaths)}
	if p.LanesOn() {
		l.Lanes, l.DefaultLane = p.LaneNames(), p.DefaultLane()
	}
	return l
}

// holderRefusal is refusal, or RefusedSerialHolder for another task's scope in a sideBySide project, which the
// owner answers instead of a replacement (SCENARIOS CH-62, CH-93).
func holderRefusal(p config.Project, refusal scope.Refusal) scope.Refusal {
	if refusal == scope.RefusedOtherTask && sideBySide(p) {
		return scope.RefusedSerialHolder
	}
	return refusal
}

// sideBySide is true for a serial project with serial_parallel disjoint or optimistic, whose tasks hold it together.
func sideBySide(p config.Project) bool {
	l := limits(p)
	return l.Disjoint || l.Optimistic
}

// admit decides whether task may start; an unreadable store admits nothing (SCENARIOS CH-8).
func (s *Admission) admit(ctx context.Context, p config.Project, task model.Task) (model.Admission, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return model.Admission{}, err
	}
	open, err := s.openPRsOf(ctx, p, v)
	if err != nil {
		return model.Admission{}, err
	}
	return model.Admit(task, open, limits(p), fixLaneOf(v.tasks)[task.ID]), nil
}

// fixLane returns the project's unfinished tasks marked as fix lane; a ci hold marks its fix task for good.
func (s *Admission) fixLane(ctx context.Context, p config.Project) (map[model.TaskID]bool, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return nil, err
	}
	return fixLaneOf(v.tasks), nil
}

// fixLaneOf is fixLane over tasks read just before.
func fixLaneOf(tasks []model.Task) map[model.TaskID]bool {
	fixes := map[model.TaskID]bool{}
	for _, t := range tasks {
		if t.FixLane && !t.State.Terminal() {
			fixes[t.ID] = true
		}
	}
	return fixes
}

// holdFixExtraSlots is the physical slots past max_parallel + fix_lane_slots that the fix task of an active ci hold may take.
const holdFixExtraSlots = 1

// fixLaneBusy is true when fix_lane_slots fix-lane tasks other than except hold a slot; the fix task of an active ci
// hold is never refused (SCENARIOS CH-19, CH-26, CH-28).
func (s *Admission) fixLaneBusy(ctx context.Context, p config.Project, fixes map[model.TaskID]bool,
	except model.TaskID) (bool, error) {
	busy, err := s.laneBusyCheck(ctx, p, fixes)
	if err != nil {
		return false, err
	}
	return busy(ctx, except)
}

// laneBusyCheck reads the lane's holders once and answers fixLaneBusy for any task from that snapshot, so one pass
// ranks its candidates against the same view even when a run ends meanwhile (SCENARIOS CH-22).
func (s *Admission) laneBusyCheck(ctx context.Context, p config.Project,
	fixes map[model.TaskID]bool) (func(context.Context, model.TaskID) (bool, error), error) {
	holders, err := s.laneHolders(ctx, p, fixes, "")
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, except model.TaskID) (bool, error) {
		fix, err := s.isHoldFix(ctx, p, except)
		if err != nil || fix {
			return false, err
		}
		depth, err := s.fixDepth(ctx, except, holders)
		if err != nil {
			return false, err
		}
		if depth > 0 {
			return depth > model.MaxFixDepth, nil
		}
		return laneFull(holders, except, laneSlots(p)), nil
	}, nil
}

// laneFull is true when slots or more of holders, other than except, hold a lane slot.
func laneFull(holders []model.TaskID, except model.TaskID, slots int) bool {
	n := len(holders)
	if slices.Contains(holders, except) {
		n--
	}
	return n >= slots
}

// fixDepth counts how many running lane tasks in a chain task id fixes, up to one past model.MaxFixDepth: 0 for a task
// that fixes none, 1 for the fix of a running lane task.
func (s *Admission) fixDepth(ctx context.Context, id model.TaskID, holders []model.TaskID) (int, error) {
	depth := 0
	for cur := id; depth <= model.MaxFixDepth; depth++ {
		targets, err := s.d.Store.FixWaiters(ctx, cur)
		if err != nil {
			return 0, fmt.Errorf("sched: read the targets of fix task %s: %w", cur, err)
		}
		i := slices.IndexFunc(targets, func(t model.TaskID) bool { return t != cur && slices.Contains(holders, t) })
		if i < 0 {
			return depth, nil
		}
		cur = targets[i]
	}
	return depth, nil
}

// fixDepths is fixDepth of every ready lane task, for the liveness input.
func (s *Admission) fixDepths(ctx context.Context, ready []model.Task, fixes map[model.TaskID]bool,
	holders []model.TaskID) (map[model.TaskID]int, error) {
	out := map[model.TaskID]int{}
	for _, t := range ready {
		if !fixes[t.ID] {
			continue
		}
		d, err := s.fixDepth(ctx, t.ID, holders)
		if err != nil {
			return nil, err
		}
		out[t.ID] = d
	}
	return out, nil
}

// isHoldFix is true when task is the fix task of an active ci hold of the project.
func (s *Admission) isHoldFix(ctx context.Context, p config.Project, task model.TaskID) (bool, error) {
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	return slices.ContainsFunc(holds, func(h model.Hold) bool { return h.Kind == model.HoldCI && h.FixTask == task }), nil
}

// laneHolders returns the recorded occupants of the project's fix lane other than except that hold their slot, plus
// the lane tasks being picked, in ID order. The slot is the record: a task takes it with its run's start and gives it
// up when it parks or ends (SCENARIOS FX-4). An occupant gating behind a hold that stops its merge holds no slot
// while the hold stands, as the PR lane classes it (SCENARIOS CH-20, CH-26).
func (s *Admission) laneHolders(ctx context.Context, p config.Project, fixes map[model.TaskID]bool,
	except model.TaskID) ([]model.TaskID, error) {
	occupants, err := s.d.Store.LaneOccupants(ctx, p.Name, model.LaneFix)
	if err != nil {
		return nil, fmt.Errorf("sched: %w", err)
	}
	var holders []model.TaskID
	for id := range fixes {
		if _, ok := s.picking[id]; ok && id != except && !slices.Contains(occupants, id) {
			holders = append(holders, id)
		}
	}
	for _, id := range occupants {
		if id == except {
			continue
		}
		holds, err := s.holdsLane(ctx, p, id)
		if err != nil {
			return nil, err
		}
		if holds {
			holders = append(holders, id)
		}
	}
	slices.Sort(holders)
	return holders, nil
}

// holdsLane says recorded occupant id holds its lane slot: it is not ended, post_merge or parked (paused,
// needs_owner, failed, or gating behind a hold that stops its merge), and in a serial_parallel project it does not
// wait on the owner (SCENARIOS CH-107).
func (s *Admission) holdsLane(ctx context.Context, p config.Project, id model.TaskID) (bool, error) {
	t, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read fix-lane task %s of %s: %w", id, p.Name, err)
	}
	if model.LeavesLane(t.State) {
		return false, nil
	}
	var held bool
	if t.State == model.TaskGating {
		pr, err := s.host.taskPR(ctx, t)
		if err != nil {
			return false, err
		}
		if _, held, err = s.d.Store.MergeHold(ctx, p.Name, id, pr); err != nil {
			return false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
		}
	}
	class := model.ClassOf(t.State, held, false)
	if class == model.ClassParked {
		return false, nil
	}
	waits, err := s.awaitsOwner(ctx, p, t, class, "")
	return !waits, err
}

// holdFixTask returns the startable fix task of an active ci hold that no stop hold blocks.
func (s *Admission) holdFixTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	ready, err := s.startable(ctx, p, v)
	if err != nil {
		return model.Task{}, false, err
	}
	for _, t := range ready {
		fix, err := s.isHoldFix(ctx, p, t.ID)
		if err != nil {
			return model.Task{}, false, err
		}
		if !fix {
			continue
		}
		plain := func(ctx context.Context, p config.Project, t model.Task) (model.Hold, bool, error) {
			return s.d.Store.DispatchHold(ctx, p.Name, t.ID)
		}
		if ok, err := s.startableTask(ctx, p, t, plain); err != nil || ok {
			return t, err == nil, err
		}
	}
	return model.Task{}, false, nil
}

// laneSlots is the project's fix_lane_slots; a config built without the schema default reads as the default.
func laneSlots(p config.Project) int {
	return cmp.Or(p.FixLaneSlots, model.DefaultFixLaneSlots)
}

// fixLaneTask returns the startable fix-lane task that no hold blocks and no other fix-lane task keeps waiting.
func (s *Admission) fixLaneTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	fixes := fixLaneOf(v.tasks)
	if len(fixes) == 0 {
		return model.Task{}, false, nil
	}
	ready, err := s.startable(ctx, p, v)
	if err != nil {
		return model.Task{}, false, err
	}
	slices.SortStableFunc(ready, func(a, b model.Task) int { return cmp.Compare(a.FixLaneSeq, b.FixLaneSeq) })
	laneBusy, err := s.laneBusyCheck(ctx, p, fixes)
	if err != nil {
		return model.Task{}, false, err
	}
	for _, t := range ready {
		if !fixes[t.ID] {
			continue
		}
		busy, err := laneBusy(ctx, t.ID)
		if err != nil {
			return model.Task{}, false, err
		}
		if busy {
			continue
		}
		if ok, err := s.startableTask(ctx, p, t, s.dispatchHold); err != nil || ok {
			return t, err == nil, err
		}
	}
	return model.Task{}, false, nil
}
