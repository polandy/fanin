package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// NeverStartedDetail leads the detail of a run that was starting, with no worker, when fanind restarted.
const NeverStartedDetail = "never started: "

// resume observes every live run of a scheduled project again and arms its missing timers; a run without a
// stored pane keeps its slot and starts nothing (SCENARIOS SP-10, SP-11). Then each task's loop state resumes
// (SP-18).
func (s *Reconciler) resume(ctx context.Context) error {
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the open tasks: %w", err)
	}
	armed, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the armed timers: %w", err)
	}
	for _, t := range tasks {
		p, ok := s.host.project(t.Project)
		if !ok {
			continue
		}
		run, live, err := s.liveRun(ctx, p, t)
		if err != nil {
			return err
		}
		if !live {
			continue
		}
		log := s.logFor(p.Name, t.ID, run.ID)
		if run.Worker.Agent == "" || run.Worker.Pane == "" {
			w := &watch{project: p.Name, run: run, host: runHost(OnTaskHost(p, t), run)}
			s.host.watchedRuns()[run.ID] = w
			s.host.lose(w)
			log.ErrorContext(ctx, "sched: status of "+run.Worker.Agent+" unknown, no second worker started",
				"err", fmt.Errorf("%w: run %s in state %s has no pane stored", ErrStatusUnknown, run.ID, run.State))
			continue
		}
		if err := s.armMissing(ctx, p.Name, t.ID, run, armed); err != nil {
			return fmt.Errorf("sched: resume: arm the timers of %s: %w", t.ID, err)
		}
		s.host.watch(ctx, p.Name, run)
		log.InfoContext(ctx, "sched: resumed run", "agent", run.Worker.Agent)
	}
	return s.resumeLoop(ctx, tasks, armed)
}

// liveRun is the live run of open task t that resume adopts; a run that never started is requeued and not live.
func (s *Reconciler) liveRun(ctx context.Context, p config.Project, t model.Task) (model.Run, bool, error) {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return model.Run{}, false, fmt.Errorf("sched: resume: read the runs of %s: %w", t.ID, err)
	}
	if len(runs) == 0 || runs[len(runs)-1].State.Terminal() {
		return model.Run{}, false, nil
	}
	run := runs[len(runs)-1]
	if run.State == model.RunStarting && run.Worker.Pane == "" {
		if err := s.neverStarted(ctx, p.Name, t, run); err != nil {
			return model.Run{}, false, fmt.Errorf("sched: resume: requeue %s: %w", t.ID, err)
		}
		return model.Run{}, false, nil
	}
	return run, true, nil
}

// neverStarted ends a run that was starting with no worker when fanind stopped and queues its task for a fresh
// run (SCENARIOS SP-20); nothing else would ever finish that spawn.
func (s *Reconciler) neverStarted(ctx context.Context, project string, task model.Task, run model.Run) error {
	detail := NeverStartedDetail + run.Worker.Agent + " had no terminal when fanind restarted"
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, task.ID, model.TaskQueued, detail)
	})
	if err != nil {
		return err
	}
	s.logFor(project, task.ID, run.ID).WarnContext(ctx, "sched: run never started, task queued again",
		"agent", run.Worker.Agent)
	return nil
}

// armMissing arms the stall and timeout timers a working or stalled run lacks.
func (s *Reconciler) armMissing(ctx context.Context, project string, task model.TaskID, run model.Run,
	armed []store.Timer) error {
	if run.State != model.RunWorking && run.State != model.RunStalled {
		return nil
	}
	have := map[string]bool{}
	for _, t := range armed {
		if t.TaskID == task {
			have[t.Kind] = true
		}
	}
	var missing []string
	for _, kind := range []string{TimerStall, TimerTimeout} {
		if !have[kind] {
			missing = append(missing, kind)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	p, _ := s.host.project(project)
	now := s.d.Clock.Now()
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return armTimers(ctx, tx, p, task, now, missing...)
	})
}
