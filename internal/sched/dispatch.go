package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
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

// fillChecked fills p, checks its invariants and fills it again once the check freed a stale lane slot; a project whose
// queued tasks all wait for their host gets the check alone (RH-31).
func (s *Admission) fillChecked(ctx context.Context, p config.Project) error {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return err
	}
	held, err := s.d.hostsHold(ctx, p, v.tasks)
	if err != nil {
		return err
	}
	if held {
		_, err := s.host.checkInvariants(ctx, p)
		return err
	}
	if err := s.host.fillGapped(ctx, p); err != nil {
		return err
	}
	healed, err := s.host.checkInvariants(ctx, p)
	if err != nil || !healed {
		return err
	}
	return s.host.fillGapped(ctx, p)
}

// fill starts the project's start now tasks, then its ready tasks, owner tasks first, until no slot or no task is left.
func (s *Admission) fill(ctx context.Context, p config.Project) error {
	defer clear(s.passed)
	if err := s.host.fillFirst(ctx, p); err != nil {
		return err
	}
	for !s.host.paused(p.Name) && s.gaps.scans[p.Name] == 0 {
		if s.turn.limit > 0 && s.turn.started >= s.turn.limit {
			return nil
		}
		load, err := s.load(ctx, p)
		if err != nil {
			return err
		}
		if err := s.reserveReturns(ctx, p, &load); err != nil {
			return err
		}
		slot, next := s.slotFor(load, p)
		if slot == 0 {
			return nil
		}
		task, ok, err := s.pickInOrder(ctx, p, next)
		if err != nil || !ok {
			return err
		}
		note := ""
		if task.FixLane {
			note = laneStartNote
		}
		started, err := s.startPicked(ctx, p, task, slot, load.taken, note)
		if err != nil {
			return err
		}
		if started {
			s.turn.started++
		}
	}
	return s.host.fillPausedLane(ctx, p)
}

// slotFor is the free slot of the next start and the pick that fills it: a ready task within max_parallel, else a
// fix-lane task in a lane slot, else the fix task of an active ci hold; slot 0 when none is free.
func (s *Admission) slotFor(load load, p config.Project) (int, pickFunc) {
	if slot := load.free(p.MaxParallel); slot != 0 {
		return slot, s.nextTask
	}
	if slot := load.free(p.MaxParallel + laneSlots(p)); slot != 0 {
		return slot, s.fixLaneTask
	}
	return load.free(p.MaxParallel + laneSlots(p) + holdFixExtraSlots), s.holdFixTask
}

// pickFunc chooses the next task of a project to start; ok is false when none may.
type pickFunc func(ctx context.Context, p config.Project) (task model.Task, ok bool, err error)

// pickInOrder is next, asked again while the queue order changed during the pick: next reads the order first and then
// what is free, so a move committed before a slot freed always decides who takes it (SCENARIOS CH-90).
func (s *Admission) pickInOrder(ctx context.Context, p config.Project, next pickFunc) (model.Task, bool, error) {
	before, err := s.host.view(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	for {
		task, ok, err := next(ctx, p)
		if err != nil || !ok {
			return model.Task{}, false, err
		}
		after, err := s.host.view(ctx, p)
		if err != nil {
			return model.Task{}, false, err
		}
		if sameOrder(before.tasks, after.tasks) {
			return task, true, nil
		}
		before = after
	}
}

// nextTask returns the first unblocked ready task: high, normal, then low, then open PR, then milestone work (MS-4),
// then owner, then one that overlaps no active PR, then the owner's rank, then task ID (CH-6, CH-7, CH-25, CH-42). A task
// the PR limits refuse waits; the fix lane and a continued PR pass them (CH-8).
func (s *Admission) nextTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	v, err := s.host.view(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	ready, err := s.startable(ctx, p, v)
	if err != nil {
		return model.Task{}, false, err
	}
	open, err := s.openPRsOf(ctx, p, v)
	if err != nil {
		return model.Task{}, false, err
	}
	fixes := fixLaneOf(v.tasks)
	laneBusy, err := s.laneBusyCheck(ctx, p, fixes)
	if err != nil {
		return model.Task{}, false, err
	}
	backoff, err := s.host.backingOff(ctx, p.Name)
	if err != nil {
		return model.Task{}, false, err
	}
	overlap := s.host.overlapping(ctx, p, ready, open, fixes)
	sortPickOrder(ready, overlap)
	if i := slices.IndexFunc(ready, func(t model.Task) bool { return t.ID == s.turn.first }); i > 0 {
		first := ready[i]
		ready = slices.Insert(slices.Delete(ready, i, i+1), 0, first)
	}
	var ceiling model.TaskID
	for _, t := range ready {
		if backoff[t.ID] {
			continue
		}
		if adm := model.Admit(t, open, limits(p), fixes[t.ID]); !adm.Admit {
			if adm.Ceiling && ceiling == "" {
				ceiling = t.ID
			}
			continue
		}
		if picked, ok, err := s.tryReady(ctx, p, t, fixes[t.ID], laneBusy); err != nil || ok {
			return picked, ok, err
		}
	}
	return model.Task{}, false, s.watchParked(ctx, p, open, ceiling, true)
}

// tryReady picks admitted task t unless its fix lane is busy or a dispatch hold keeps it back.
func (s *Admission) tryReady(ctx context.Context, p config.Project, t model.Task, fix bool,
	laneBusy func(context.Context, model.TaskID) (bool, error)) (model.Task, bool, error) {
	if fix {
		busy, err := laneBusy(ctx, t.ID)
		if err != nil || busy {
			return model.Task{}, false, err
		}
	}
	ok, err := s.startableTask(ctx, p, t, s.dispatchHold)
	return t, ok, err
}

// begin runs a plan task's planner (PL-3), spawns an owner task at once, and runs the picker first for any other
// task (SCENARIOS PK-6) under a lease; a pick that outlives it spawns with no hint (SCENARIOS WD-9). started says
// whether a worker, a picker or a planner runs for the task now (SCENARIOS OC-72).
func (s *Admission) begin(ctx context.Context, p config.Project, task model.Task, slot int,
	taken []string) (started bool, err error) {
	if task.Shape == model.ShapePlan {
		err := s.host.beginPlan(ctx, p, task, slot)
		_, started := s.picking[task.ID]
		return started, err
	}
	cont, err := s.host.continueFresh(ctx, p, task)
	if err != nil || cont.held {
		return false, err
	}
	if cont.ok {
		if lead, ok, err := s.host.runaway(ctx, task.ID); err != nil || ok {
			if err != nil {
				return false, err
			}
			return false, s.host.parkRunaway(ctx, p, cont.last, lead)
		}
		return s.spawnRun(ctx, p, task, slot, cont.last.Hint, "", cont.last.Branch, cont.handover)
	}
	if task.OwnerTask {
		return s.spawn(ctx, p, task, slot, task.Prompt, "")
	}
	host, ok, err := s.pickHost(ctx, p, task)
	if err != nil || !ok {
		return false, err
	}
	class, err := s.placeClass(ctx, task)
	if err != nil {
		return false, err
	}
	l, actx, err := s.host.takeLease(ctx, p, task.ID, model.LeasePick, "", func(ctx context.Context) error {
		s.picked(ctx, p, task.ID, slot, pick.Result{}, ErrLeaseExpired)
		return nil
	})
	if err != nil {
		return false, err
	}
	if paused, err := s.consumePause(ctx, p, task); err != nil || paused {
		s.host.endLease(ctx, l)
		return false, err
	}
	s.picking[task.ID] = reservation{project: p.Name, slot: slot, host: host, class: class}
	req := pick.Request{Project: p.Name, Forge: pick.Forge(s.d.Config.Forges[p.Forge].Kind), Dir: p.Path,
		BaseBranch: p.Base, Model: p.Roles.Picker.Model, TodoFile: p.TodoFile, InProgress: taken}
	log := s.logFor(p.Name, task.ID, "")
	s.host.goCounted(actx, log, func(ctx context.Context) {
		res, err := s.d.Picker.Pick(ctx, req)
		s.host.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.host.endLease(ctx, l) {
				return
			}
			s.picked(ctx, p, task.ID, slot, res, err)
		})
	})
	return true, nil
}

// PickedWaitsLog is logged when a picked task stays queued for a branch or for the work of a task it replaces
// (SCENARIOS SP-42).
const PickedWaitsLog = "sched: the picked task waits for its branch or for the work of a task it replaces"

// picked spawns the picked task, ends the task idle on NOTHING (PK-3), and spawns with no hint on a failed
// pick, so the worker chooses its own task (PK-4).
func (s *Admission) picked(ctx context.Context, p config.Project, id model.TaskID, slot int, res pick.Result,
	perr error) {
	delete(s.picking, id)
	if ctx.Err() != nil {
		return
	}
	log := s.logFor(p.Name, id, "")
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.host.fail(ctx, fmt.Errorf("sched: read task %s after its pick: %w", id, err))
		return
	}
	if task.State != model.TaskQueued {
		return
	}
	if why, err := s.d.startHold(ctx, p, task); err != nil {
		s.host.fail(ctx, err)
		return
	} else if why != "" {
		log.InfoContext(ctx, "sched: the picked task waits for the host", "reason", why)
		return
	}
	if h, held, err := s.dispatchHold(ctx, p, task); err != nil {
		s.host.fail(ctx, fmt.Errorf("sched: read the holds of %s before a spawn: %w", p.Name, err))
		return
	} else if held {
		log.InfoContext(ctx, "sched: "+heldDetail(h), "hold", h.ID, "reason", h.Reason)
		return
	}
	if adm, err := s.admit(ctx, p, task); err != nil {
		s.host.fail(ctx, fmt.Errorf("sched: read the open PRs of %s before a spawn: %w", p.Name, err))
		return
	} else if !adm.Admit {
		log.InfoContext(ctx, "sched: "+adm.Reason())
		return
	}
	if err := s.host.recordUsage(ctx, p, id, model.PhasePick, pickUsageWhat, p.Roles.Picker.Model, res.Usage); err != nil {
		s.host.fail(ctx, err)
		return
	}
	if res.Fallback {
		if err := s.recordPickFallback(ctx, p, id, perr); err != nil {
			s.host.fail(ctx, err)
			return
		}
	}
	var hint, mdl string
	switch {
	case perr != nil:
		log.WarnContext(ctx, "sched: pick failed, the worker chooses its own task", "err", perr)
	case res.Idle:
		log.InfoContext(ctx, "sched: picker found nothing, no worker started", "reason", res.Reason)
		s.host.end(ctx, task, IdleDetail+res.Reason, false)
		return
	default:
		hint, mdl = res.Task, res.Model
	}
	if wait, err := s.host.branchWait(ctx, p, task); err != nil {
		s.host.fail(ctx, fmt.Errorf("sched: read what %s waits for before a spawn: %w", id, err))
		return
	} else if wait {
		log.InfoContext(ctx, PickedWaitsLog)
		return
	}
	if _, err := s.spawn(ctx, p, task, slot, hint, mdl); err != nil {
		s.host.fail(ctx, err)
	}
}

// IdleDetail leads the detail of a task the picker found nothing for.
const IdleDetail = "idle: "

// spawn writes the run row, then starts the worker in the background; a failed spawn is a failed run (SP-8). It says
// whether it wrote a run.
func (s *Admission) spawn(ctx context.Context, p config.Project, task model.Task, slot int, hint,
	picked string) (bool, error) {
	return s.spawnRun(ctx, p, task, slot, hint, picked, "", prompt.Handover{})
}

// spawnRun is spawn for a run on branch whose prompt ends with ho, if it has a reason. Its placement answer binds: the
// start is booked in the same step, so two projects cannot both take a host's last room.
func (s *Admission) spawnRun(ctx context.Context, p config.Project, task model.Task, slot int, hint, picked,
	branch string, ho prompt.Handover) (bool, error) {
	log := s.logFor(p.Name, task.ID, "")
	at, err := s.place(ctx, p, task)
	if err != nil {
		return false, err
	}
	if at.Host == "" {
		log.InfoContext(ctx, "sched: the task waits, no host takes its start now")
		return false, nil
	}
	if len(at.Candidates) > 1 {
		log.InfoContext(ctx, "sched: the task starts on one of the project's hosts", "host", at.Host, "others", placeWhy(at))
	}
	p = onHost(p, at.Host)
	doc, err := s.handoverDoc(ctx, p, task, hint, ho)
	if err != nil {
		return false, err
	}
	spec, choice, err := s.spec(ctx, p, task, hint, picked, doc)
	if err != nil {
		log.ErrorContext(ctx, "sched: task refused", "err", err)
		s.host.end(ctx, task, err.Error(), true)
		return false, nil //nolint:nilerr // a refused task is ended failed, not a failed step
	}
	if isRemote(p) {
		branch = cmp.Or(spec.Branch, branch) // the only branch fanin_push takes from the host (RH-36)
	}
	s.host.dropFallback(task.ID)
	s.host.beforeSpawn(task.ID)
	var run model.Run
	var superseded []model.Run
	paused := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := unedited(ctx, tx, task); err != nil {
			return err
		}
		if paused, err = consumePauseOf(ctx, tx, p, task); err != nil || paused {
			return err
		}
		if superseded, err = endLiveRuns(ctx, tx, task.ID); err != nil {
			return err
		}
		run, err = writeRun(ctx, tx, task, hostName(p), slot, hint, branch, choice)
		return err
	})
	if editedSinceRead(ctx, log, err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: spawn task %s: %w", task.ID, err)
	}
	if paused {
		s.host.stoppedProjects()[p.Name] = true
		log.InfoContext(ctx, "sched: paused before the next worker")
		return false, nil
	}
	s.d.Placer.Started(at.Host, run.ID, s.d.Clock.Now())
	s.host.closeSuperseded(ctx, p, superseded)
	s.host.launch(ctx, p, task, run, spec)
	return true, nil
}

// RunID is the ID of the task's run number n.
func RunID(task model.TaskID, n int) model.RunID {
	return model.RunID(fmt.Sprintf("%s-run-%d", task, n))
}
