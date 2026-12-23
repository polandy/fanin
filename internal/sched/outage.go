package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TimerForgeOutage polls the forge's status page for a task whose gate met a forge CI outage (SCENARIOS GH-56).
const TimerForgeOutage = "forge_outage"

// The merge hold and the logs of a forge CI outage (see SCENARIOS GH-56).
const (
	// OutageHoldReason leads the reason of the merge hold a forge CI outage sets.
	OutageHoldReason = "forge CI outage "
	// OutagePersists is the broken-gate cause of a startup_failure that outlived the forge's recovery.
	OutagePersists = "startup_failure persists after the forge reported operational and one re-run: "
	// OutageHeldLog is logged when a forge CI outage holds the project's merges.
	OutageHeldLog = "sched: forge CI outage, merges held until the forge reports operational"
	// OutageDegradedLog is logged for a status poll that did not report operational.
	OutageDegradedLog = "sched: forge CI outage, the forge is not operational yet"
	// OutageLiftedLog is logged when the forge reported operational and the failed runs were rerun.
	OutageLiftedLog = "sched: forge CI outage over, runs rerun and merge hold lifted"
	// OutageOrphaned is why the reconcile pass lifts an outage hold no gating task polls for any more.
	OutageOrphaned = "no gating task waits on the forge CI outage any more"
)

// ForgeOutages reads the forge's public status and reruns the workflow runs an outage kept from starting (GH-56).
type ForgeOutages interface {
	// Health reads the status page component of p's forge; an unreadable page is an error, never a status.
	Health(ctx context.Context, p config.Project) (forge.Health, error)
	// Rerun reruns the runs of head in p's repo that ended in startup_failure and returns their ids.
	Rerun(ctx context.Context, p config.Project, head string) ([]int64, error)
}

// forgeOutage holds p's merges on a forge CI outage and arms the task's status poll; a startup_failure on a head
// whose runs were rerun once after the forge recovered is a broken gate (SCENARIOS GH-56).
func (s *Scheduler) forgeOutage(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result) error {
	why := strings.Join(res.Reasons, "; ")
	if s.d.Outages == nil {
		return s.gateBroken(ctx, p, run, pr, why)
	}
	steps, err := s.outageSteps(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if steps[model.OutageRerun] == res.Head {
		if err := s.outageEvent(ctx, p, run.TaskID, model.OutagePersisted, res.Head, why); err != nil {
			return err
		}
		return s.gateBroken(ctx, p, run, pr, OutagePersists+why)
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	ref := "#" + strconv.Itoa(pr)
	var id string
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if id, err = outageHold(ctx, tx, p.Name, OutageHoldReason+ref+": "+why); err != nil {
			return err
		}
		if !hasTimer(timers, run.TaskID, TimerForgeOutage) {
			if _, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerForgeOutage,
				DueAt: s.d.Clock.Now().Add(p.Gate.GitHub.StatusInterval.Std())}); err != nil {
				return err
			}
		}
		_, err = tx.AppendEvent(ctx, outageEv(p.Name, run.TaskID, model.OutageHeld, res.Head,
			"merge hold "+id+": "+why, s.d.Clock.Now()))
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: hold the merges of %s on a forge CI outage: %w", p.Name, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, OutageHeldLog, "pr", ref, "hold", id, "why", why)
	return nil
}

// outageHold returns the id of project's active forge outage merge hold, setting one with reason when there is none.
func outageHold(ctx context.Context, tx *store.Tx, project, reason string) (string, error) {
	hs, err := tx.Holds(ctx, project)
	if err != nil {
		return "", err
	}
	for _, h := range hs {
		if h.Kind == model.HoldMerge && strings.HasPrefix(h.Reason, OutageHoldReason) {
			return h.ID, nil
		}
	}
	return tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldMerge, Reason: reason})
}

// fireForgeOutage polls the status page off the loop; once it reports operational the task's failed runs are rerun
// once, the outage hold is lifted and the gate reads again. Not operational or unreadable keeps the hold.
func (s *Scheduler) fireForgeOutage(ctx context.Context, p config.Project, t store.Timer) error {
	task, err := s.d.Store.Task(ctx, t.TaskID)
	if err != nil {
		return err
	}
	if task.State != model.TaskGating || s.d.Outages == nil {
		return s.rearm(ctx, t, time.Time{}, nil)
	}
	if err := s.rearm(ctx, t, s.d.Clock.Now().Add(p.Gate.GitHub.StatusInterval.Std()), nil); err != nil {
		return err
	}
	if s.outageReading[t.TaskID] {
		return nil
	}
	steps, err := s.outageSteps(ctx, t.TaskID)
	if err != nil {
		return err
	}
	head := steps[model.OutageHeld]
	s.outageReading[t.TaskID] = true
	log := s.logFor(p.Name, t.TaskID, "")
	s.goCounted(ctx, log, func(ctx context.Context) {
		health, readErr := s.d.Outages.Health(ctx, p)
		var ids []int64
		if readErr == nil && health.Operational {
			ids, readErr = s.d.Outages.Rerun(ctx, p, head)
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.outageReading, t.TaskID)
			var err error
			switch {
			case readErr != nil:
				err = s.outageEvent(ctx, p, t.TaskID, model.OutageDegraded, head, readErr.Error())
			case !health.Operational:
				err = s.outageEvent(ctx, p, t.TaskID, model.OutageDegraded, head, health.Text)
			default:
				err = s.outageOver(ctx, p, t.TaskID, head, ids)
			}
			if err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: forge outage of %s: %w", t.TaskID, err))
			}
		})
	})
	return nil
}

// outageOver records the rerun, lifts the outage hold of p, disarms the poll and reads the task's gate again.
func (s *Scheduler) outageOver(ctx context.Context, p config.Project, id model.TaskID, head string, ids []int64) error {
	now := s.d.Clock.Now()
	runs := make([]string, len(ids))
	for i, n := range ids {
		runs[i] = strconv.FormatInt(n, 10)
	}
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the armed timers: %w", err)
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, outageEv(p.Name, id, model.OutageRerun, head,
			"rerun of runs "+strings.Join(runs, ", "), now)); err != nil {
			return err
		}
		hs, err := tx.Holds(ctx, p.Name)
		if err != nil {
			return err
		}
		lifted := "no outage hold left"
		for _, h := range hs {
			if h.Kind == model.HoldMerge && strings.HasPrefix(h.Reason, OutageHoldReason) {
				if err := tx.LiftHoldBecause(ctx, h.ID, "the forge reports operational"); err != nil {
					return err
				}
				lifted = "merge hold " + h.ID + " lifted"
			}
		}
		for _, tm := range timers {
			if tm.TaskID == id && tm.Kind == TimerForgeOutage {
				if err := tx.DisarmTimer(ctx, tm.ID); err != nil {
					return err
				}
			}
		}
		_, err = tx.AppendEvent(ctx, outageEv(p.Name, id, model.OutageLifted, head, lifted, now))
		return err
	})
	if err != nil {
		return err
	}
	s.logFor(p.Name, id, "").InfoContext(ctx, OutageLiftedLog, "head", head, "runs", runs)
	return s.regateOutage(ctx, p, id)
}

// regateOutage starts a fresh gate episode of gating task id after an outage.
func (s *Scheduler) regateOutage(ctx context.Context, p config.Project, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return err
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return err
	}
	run, pr, ok := gatedPR(task, runs)
	if task.State != model.TaskGating || !ok {
		return nil
	}
	s.gates[id] = gate.State{}
	if s.busy[id] != turnIdle {
		s.busy[id] = turnAgain
		return nil
	}
	return s.gateTurn(ctx, p, run, pr)
}

// outageSteps maps each outage step of task id to the head of its latest event.
func (s *Scheduler) outageSteps(ctx context.Context, id model.TaskID) (map[model.OutageStep]string, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read the events of %s: %w", id, err)
	}
	steps := map[model.OutageStep]string{}
	for _, ev := range evs {
		if ev.Type == model.EventForgeOutage {
			steps[model.OutageStep(ev.Attrs[model.AttrOutageStep])] = ev.Attrs[model.AttrHead]
		}
	}
	return steps, nil
}

// outageEvent appends one forge_outage step of task id.
func (s *Scheduler) outageEvent(ctx context.Context, p config.Project, id model.TaskID, step model.OutageStep, head,
	detail string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, outageEv(p.Name, id, step, head, detail, s.d.Clock.Now()))
		return err
	})
	if err == nil && step == model.OutageDegraded {
		s.logFor(p.Name, id, "").InfoContext(ctx, OutageDegradedLog, "status", detail)
	}
	return err
}

func outageEv(project string, id model.TaskID, step model.OutageStep, head, detail string, at time.Time) model.Event {
	return model.Event{Type: model.EventForgeOutage, Project: project, TaskID: id, At: at,
		Detail: string(step) + ": " + detail,
		Attrs:  model.Attrs{model.AttrOutageStep: string(step), model.AttrHead: head}}
}

// liftOrphanOutages lifts each forge outage merge hold of a scheduled project that no gating task polls for any
// more, such as after a cancel (SCENARIOS GH-56).
func (s *Scheduler) liftOrphanOutages(ctx context.Context, pr progress) error {
	polled := map[string]bool{}
	for _, t := range pr.tasks {
		if t.State == model.TaskGating && hasTimer(pr.timers[t.ID], t.ID, TimerForgeOutage) {
			polled[t.Project] = true
		}
	}
	hs, err := s.d.Store.AllHolds(ctx)
	if err != nil {
		return fmt.Errorf("sched: reconcile: read the holds: %w", err)
	}
	var lifted []model.Hold
	for _, h := range hs {
		if _, ok := s.project(h.Project); ok && !polled[h.Project] && h.Kind == model.HoldMerge &&
			strings.HasPrefix(h.Reason, OutageHoldReason) {
			lifted = append(lifted, h)
		}
	}
	if len(lifted) == 0 {
		return nil
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, h := range lifted {
			if err := tx.LiftHoldBecause(ctx, h.ID, OutageOrphaned); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: reconcile: lift the forge outage holds no task polls for: %w", err)
	}
	for _, h := range lifted {
		s.logFor(h.Project, "", "").InfoContext(ctx, OutageOrphaned, "hold", h.ID)
	}
	return nil
}
