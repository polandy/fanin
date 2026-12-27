package sched

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// HostHealth is the probed health of each remote worker host; *hosthealth.Monitor is the real one (RH-28).
type HostHealth interface {
	// Health is host's newest health; ok is false for a host nobody probes.
	Health(host string) (h model.HostHealth, ok bool)
}

// spareHost is the reason the run timers spare a run whose host is not up, as logged.
const spareHost = "host not up"

// hostOwedKind marks a held step of a gating task as in flight, so the reconcile pass repairs no gate gap for it.
const hostOwedKind model.LeaseKind = "host"

// hostOwed is a handover or nudge that waits for its host; state is the one host_held recorded.
type hostOwed struct {
	project string
	task    model.TaskID
	state   model.HostState
	step    func(ctx context.Context, p config.Project) error
}

// hostDown is the health of a remote host that is not up; false for the local host and one that is up. A host
// nobody probes is unreachable: no start is a guess (RH-31).
func (d *Deps) hostDown(host string) (model.HostHealth, bool) {
	if host == "" || host == config.HostLocal {
		return model.HostHealth{}, false
	}
	if d.Hosts != nil {
		if h, ok := d.Hosts.Health(host); ok {
			return h, !h.Up()
		}
	}
	return model.HostHealth{State: model.HostUnreachable, Cause: "no health probe runs for this host"}, true
}

// hostHold is the admission reason `host <name> <state>` of a project whose host is not up, else "".
func (d *Deps) hostHold(p config.Project) string {
	h, down := d.hostDown(p.Host)
	if !down {
		return ""
	}
	return model.HostReason(p.Host, h.State)
}

// runHost is the host run lives on; p is on the host of its task.
func runHost(p config.Project, run model.Run) string { return cmp.Or(run.Worker.Host, p.Host) }

// storedHost is the host stored with run's worker: a remote project's names the host the fleet lists the run on
// (RH-30); a local one stays as it is.
func storedHost(p config.Project, run model.Run) string {
	if isRemote(p) {
		return runHost(p, run)
	}
	return run.Worker.Host
}

// watchDown reports whether w's host is not up.
func (s *Scheduler) watchDown(w *watch) bool {
	if _, ok := s.project(w.project); !ok {
		return false
	}
	_, down := s.d.hostDown(w.host)
	return down
}

// park stops observing w while its host is not up: the status is unknown and no retry is armed (RH-31).
func (s *Scheduler) park(w *watch) {
	if w.cancel != nil {
		w.cancel()
	}
	w.gen++
	w.hostDown, w.streaming, w.seen, w.last = true, false, false, runtime.RunEvent{}
	w.retryAt, w.backoff, w.bgSince = time.Time{}, 0, time.Time{}
	w.unknown = true
	if w.unknownSince.IsZero() {
		w.unknownSince = s.d.Clock.Now()
	}
}

// syncHosts parks each watch whose host went down, and observes it again with a fresh stall window once the host is
// up; then the steps the hosts held run (RH-31).
func (s *Scheduler) syncHosts(ctx context.Context) {
	for _, w := range s.watched {
		down := s.watchDown(w)
		log := s.logFor(w.project, w.run.TaskID, w.run.ID)
		switch {
		case down && !w.hostDown:
			s.park(w)
			log.WarnContext(ctx, "sched: worker status unknown, its host is not up", "agent", w.run.Worker.Agent)
		case !down && w.hostDown:
			w.hostDown, w.activity = false, s.d.Clock.Now()
			log.InfoContext(ctx, "sched: host is up, observing the worker again", "agent", w.run.Worker.Agent)
			if w.run.Worker.Pane != "" {
				s.observe(ctx, w)
			}
		}
	}
	for id, o := range maps.Clone(s.hostOwes) { // a step may owe itself again
		p, ok := s.project(o.project)
		if ok && s.errHeld(p.Name) {
			continue
		}
		if err := s.payHost(ctx, p, ok, id, o); err != nil {
			s.holdProject(ctx, o.project, s.logFor(o.project, o.task, id), err)
		}
	}
}

// payHost runs the step the host of run id held once it is up; the step of a run that ended meanwhile is dropped.
func (s *Scheduler) payHost(ctx context.Context, p config.Project, configured bool, id model.RunID, o hostOwed) error {
	runs, err := s.d.Store.Runs(ctx, o.task)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s for its held step: %w", o.task, err)
	}
	task, err := s.d.Store.Task(ctx, o.task)
	if err != nil {
		return fmt.Errorf("sched: read task %s for its held step: %w", o.task, err)
	}
	last := runs[len(runs)-1]
	if !configured || last.ID != id || last.State.Terminal() ||
		(task.State != model.TaskRunning && task.State != model.TaskGating) {
		s.dropOwed(id, o)
		return nil
	}
	if _, down := s.d.hostDown(runHost(OnTaskHost(p, task), last)); down {
		return nil
	}
	s.dropOwed(id, o)
	if err := o.step(ctx, p); err != nil {
		s.oweHost(id, o)
		return err
	}
	return nil
}

func (s *Scheduler) oweHost(id model.RunID, o hostOwed) {
	if s.retries.pending == nil {
		s.retries.attempts, s.retries.pending = map[retryKey]int{}, map[retryKey]uint64{}
	}
	s.hostOwes[id] = o
	s.retries.pending[retryKey{o.task, hostOwedKind}] = 0
}

func (s *Scheduler) dropOwed(id model.RunID, o hostOwed) {
	delete(s.hostOwes, id)
	delete(s.retries.pending, retryKey{o.task, hostOwedKind})
}

// holdForHost keeps step, named what, until the host of run is up and records host_held once per run and state; it
// reports whether it did (RH-31).
func (s *Scheduler) holdForHost(ctx context.Context, p config.Project, run model.Run, what string,
	step func(ctx context.Context, p config.Project) error) (bool, error) {
	p, err := s.d.onHostOf(ctx, p, run.TaskID)
	if err != nil {
		return true, err
	}
	host := runHost(p, run)
	h, down := s.d.hostDown(host)
	if !down {
		return false, nil
	}
	if s.hostOwes[run.ID].state != h.State {
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHostHeld, Project: p.Name, TaskID: run.TaskID,
				RunID: run.ID, Detail: what + " waits: " + model.HostReason(host, h.State),
				Attrs: model.Attrs{model.AttrHost: host, model.AttrHostState: string(h.State)}})
			return err
		})
		if err != nil {
			return true, fmt.Errorf("sched: record the held %s of run %s: %w", what, run.ID, err)
		}
	}
	s.oweHost(run.ID, hostOwed{project: p.Name, task: run.TaskID, state: h.State, step: step})
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: step waits for the host", "step", what, "host", host,
		"state", h.State, "cause", h.Cause)
	return true, nil
}

// holdHandover is holdForHost for a handover, which also starts no run off its endpoint's host: the task goes to
// fallback with the reason (LD-33). While the endpoint has no free session it waits (LD-36).
func (s *Scheduler) holdHandover(ctx context.Context, p config.Project, run model.Run, fallback model.TaskState,
	step func(ctx context.Context, p config.Project) error) (bool, error) {
	held, err := s.holdForHost(ctx, p, run, "handover", step)
	if err != nil || held {
		return held, err
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return true, fmt.Errorf("sched: read task %s for its handover: %w", run.TaskID, err)
	}
	p = OnTaskHost(p, task)
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	why := s.d.offEndpoint(p, kind, hostName(p))
	if why.Kind == "" {
		full, err := s.kindFull(ctx, kind, task.ID)
		if err != nil || full.Kind == "" {
			return err != nil, err
		}
		s.oweHost(run.ID, hostOwed{project: p.Name, task: run.TaskID, step: step})
		s.logFor(p.Name, run.TaskID, run.ID).DebugContext(ctx, "sched: the handover waits", "reason", full.Text)
		return true, nil
	}
	return true, s.toOwner(ctx, p, run, fallback, model.StopOther, "handover refused: "+why.Text)
}

// hostHolds arms a run timer again while the run's host is not up, or its watch has not resumed since; it reports
// whether it did, so no timer nudges, stalls or ends the run (RH-31).
func (s *Timers) hostHolds(ctx context.Context, p config.Project, t store.Timer, run model.Run) (bool, error) {
	_, down := s.d.hostDown(runHost(p, run))
	w := s.host.watchOf(run.ID)
	if !down && (w == nil || !w.hostDown) {
		return false, nil
	}
	limit := p.WorkerTimeout.Std()
	switch t.Kind {
	case TimerStall:
		limit = p.StallAfter.Std()
	case TimerAwait:
		limit = FooterWait(p)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: run timer spared", "timer", t.Kind,
		"agent", run.Worker.Agent, "reason", spareHost)
	return true, s.rearm(ctx, t, s.d.Clock.Now().Add(limit),
		sparedProgress(p.Name, run, model.ProgressStallSparedPrefix+spareHost))
}
