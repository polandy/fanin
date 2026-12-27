package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// whyNoDriverLog is the log message of a task fanin why finds no driver for (SCENARIOS BR-13).
const whyNoDriverLog = "api: why: task has no driver"

func init() { RegisterBuiltin(registerWhy) }

func registerWhy(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/why", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			why, in, view, err := s.whyOf(r.Context(), model.TaskID(id))
			switch {
			case errors.Is(err, store.ErrNotFound):
				WriteError(w, http.StatusNotFound, wire.CodeNotFound,
					fmt.Sprintf("no task %q; GET /api/v1/tasks lists the open ones", id))
			case err != nil:
				s.Logger().ErrorContext(r.Context(), "api: why", "task_id", id, "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: "+err.Error())
			default:
				out := wire.Why{ReasonCode: string(why.Code), Sentence: why.Sentence, Since: why.Since, Gate: view}
				if view != nil {
					out.NextLook = nextGateTimer(in.Timers)
				}
				// A stale verdict keeps its own sentence, which names both heads (SCENARIOS UI-31).
				if view != nil && why.Code == WhyGate && in.GateHead == "" {
					out.Sentence = view.Sentence
				}
				out.Sentence = nameFailures(out.Sentence, in.Timers)
				WriteJSON(w, http.StatusOK, out)
			}
		})
	}})
}

// whyOf names what holds task id (SCENARIOS BR-12) and returns the facts it read and the gate of a gating task; a
// missing task is store.ErrNotFound.
func (s *Server) whyOf(ctx context.Context, id model.TaskID) (Why, WhyInput, *wire.Gate, error) {
	t, err := s.Source().Task(ctx, id)
	if err != nil {
		return Why{}, WhyInput{}, nil, fmt.Errorf("read task %q: %w", id, err)
	}
	in := WhyInput{Task: t}
	var view *wire.Gate
	if !t.State.Terminal() {
		f, err := s.whyFacts(ctx)
		if err != nil {
			return Why{}, in, nil, err
		}
		snap, err := s.whySnapshot(ctx, t, f)
		if err != nil {
			return Why{}, in, nil, err
		}
		if in, err = s.whyInput(ctx, t, f, snap); err != nil {
			return Why{}, in, nil, err
		}
		if i := slices.IndexFunc(snap.Tasks, func(d wire.Task) bool { return d.ID == string(t.ID) }); i >= 0 {
			view = snap.Tasks[i].Gate
		}
	}
	why := WhyOf(in)
	if why.Code == WhyNoDriver {
		s.Logger().ErrorContext(ctx, whyNoDriverLog, "task_id", t.ID, "project", t.Project, "state", t.State)
	}
	return why, in, view, nil
}

// whyFacts are the cached snapshot's facts while it answers for the present key, else read now and not stored
// (SCENARIOS AC-38).
func (s *Server) whyFacts(ctx context.Context) (snapFacts, error) {
	seq, err := s.Source().LastEventSeq(ctx)
	if err != nil {
		return snapFacts{}, fmt.Errorf("read last event: %w", err)
	}
	if e, ok := s.snap.get(s.snapKeyOf(seq, DefaultDoneSince), s.Clock().Now()); ok {
		return e.facts, nil
	}
	return s.readFacts(ctx, DefaultDoneSince)
}

// whySnapshot shapes the facts f as far as why of task t reads them: a gating task needs the whole snapshot, whose
// gate object (SCENARIOS ST-9) reads the questions and leases too.
func (s *Server) whySnapshot(ctx context.Context, t model.Task, f snapFacts) (wire.Snapshot, error) {
	if t.State == model.TaskGating {
		snap, err := s.shapeSnapshot(ctx, 0, f)
		if err != nil {
			return snap, fmt.Errorf("build the gate of task %q: %w", t.ID, err)
		}
		return snap, nil
	}
	snap := newSnapshot(s, 0)
	idx, err := s.taskSection(ctx, &snap, f)
	if err != nil {
		return snap, err
	}
	return snap, s.projectSection(ctx, &snap, f, idx)
}

// gateTimerKinds are the timers whose firing reads a gate again.
var gateTimerKinds = []string{gate.TimerRetry, gate.TimerWait, gate.TimerSettle, gate.TimerPoll}

// nextGateTimer is the due time of the first gate timer of timers, which are ordered by due time; nil without one.
func nextGateTimer(timers []ArmedTimer) *time.Time {
	i := slices.IndexFunc(timers, func(t ArmedTimer) bool { return slices.Contains(gateTimerKinds, t.Kind) })
	if i < 0 {
		return nil
	}
	return &timers[i].DueAt
}

// whyInput gathers the facts WhyOf reads about open task t; the queued wait comes from the snapshot's setWaiting.
func (s *Server) whyInput(ctx context.Context, t model.Task, f snapFacts, snap wire.Snapshot) (WhyInput, error) {
	in := WhyInput{Task: t}
	if i := slices.IndexFunc(snap.Tasks, func(d wire.Task) bool { return d.ID == string(t.ID) }); i >= 0 {
		dto := snap.Tasks[i]
		if w := dto.Waiting; w != nil {
			in.Waiting = &model.Waiting{Kind: model.WaitKind(w.Kind), Class: model.WaitClass(w.WaitKind),
				Short: w.Short, Text: w.Text, Root: model.TaskID(w.Root)}
		}
		var err error
		if in.AfterOpen, err = s.openAfter(ctx, t, dto.After); err != nil {
			return in, err
		}
		if u := dto.Undriven; u != nil {
			in.Undriven = &UndrivenFlag{Since: u.Since, Repair: model.UndrivenRepair(u.Repair)}
		}
	}
	if i := slices.IndexFunc(f.questions, func(q model.OwnerQuestion) bool { return q.TaskID == t.ID }); i >= 0 {
		in.Question = &f.questions[i]
	}
	in.Holds = f.holds
	if p := pauseOf(f.pauses, t.Project); p != nil {
		in.Paused, in.PausedSince = true, p.RequestedAt
	}
	in.Runs = f.runs[t.ID]
	if ev, ok := f.verdicts[t.ID]; ok {
		v, err := model.GateVerdictOf(ev)
		if err != nil {
			return in, fmt.Errorf("read the gate verdict of task %q (event %d): %w", t.ID, ev.Seq, err)
		}
		in.Verdict = &v
		if started := f.gateStarts[t.ID]; verdictStale(ev, v, started, started.Seq != 0) {
			in.GateHead = gateStartedHead(started)
		}
	}
	var err error
	if in.Leases, err = s.leasesOf(ctx, t.ID); err != nil {
		return in, err
	}
	if in.Timers, err = s.timersOf(ctx, t.ID); err != nil {
		return in, err
	}
	return in, s.whyWaits(ctx, f, &in)
}

// whyPull reads what the backlog pull may do with in.Task and whether it queued it (SCENARIOS CH-123).
func (s *Server) whyPull(ctx context.Context, in *WhyInput) error {
	t := in.Task
	in.Pullable = t.State == model.TaskBacklog && s.cfg.BacklogPulls != nil && s.cfg.BacklogPulls(t)
	if t.State != model.TaskQueued {
		return nil
	}
	states, err := s.Source().LatestEventsOf(ctx, model.EventTaskState, []model.TaskID{t.ID})
	if err != nil {
		return fmt.Errorf("read the task state of task %q: %w", t.ID, err)
	}
	in.Pulled = states[t.ID].Detail == store.BacklogPullDetail
	return nil
}

// whyWaits reads the planned milestone, the backlog pull, the drain, the verify and the slot wait of in.Task.
func (s *Server) whyWaits(ctx context.Context, f snapFacts, in *WhyInput) error {
	t := in.Task
	if t.State == model.TaskBacklog && t.Milestone != "" {
		m, err := s.Source().Milestone(ctx, t.Milestone)
		if err != nil {
			return fmt.Errorf("read milestone %q of task %q: %w", t.Milestone, t.ID, err)
		}
		if m.State == model.MilestonePlanned {
			in.StartsWith = m.ID
		}
	}
	if err := s.whyPull(ctx, in); err != nil {
		return err
	}
	in.Draining = s.cfg.Drain.On()
	d, on, err := s.Source().DeployDrain(ctx)
	if err != nil {
		return fmt.Errorf("read the deploy drain: %w", err)
	}
	in.DeployDraining = on && s.Clock().Now().Before(d.Until)
	if n := len(in.Runs); n > 0 {
		in.Verifying = slices.Contains(s.cfg.Drain.Verifying(), string(in.Runs[n-1].ID))
	}
	if t.State != model.TaskGating || in.Verdict == nil || in.Verdict.State != model.VerdictRed {
		return nil
	}
	waits, err := s.Source().LatestEventsOf(ctx, model.EventSlotWaitStarted, []model.TaskID{t.ID})
	if err != nil {
		return fmt.Errorf("read the slot wait of task %q: %w", t.ID, err)
	}
	if ev, ok := waits[t.ID]; !ok || ev.At.Before(t.StateSince) {
		return nil
	}
	in.SlotWait = true
	for _, o := range f.tasks {
		if o.Project == t.Project && o.State == model.TaskRunning {
			in.SlotHolders = append(in.SlotHolders, o.ID)
		}
	}
	return nil
}

// openAfter keeps the resolved after-tasks of t that are not done, or at the verified level not yet verified.
func (s *Server) openAfter(ctx context.Context, t model.Task, after []string) ([]model.TaskID, error) {
	ids := make([]model.TaskID, len(after))
	for i, id := range after {
		ids[i] = model.TaskID(id)
	}
	done, err := s.Source().DoneIDsOf(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read which after-tasks are done: %w", err)
	}
	hooks, err := s.hookOutcomes(ctx, verifiedDone([]model.Task{t}, done))
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ids, func(id model.TaskID) bool {
		return done[id] && (!t.NeedsVerified(id) || hooks[id] == model.HookPassed)
	}), nil
}

// leasesOf returns the leases in flight for task id, oldest first.
func (s *Server) leasesOf(ctx context.Context, id model.TaskID) ([]LeaseInFlight, error) {
	leases, err := s.Source().Leases(ctx)
	if err != nil {
		return nil, fmt.Errorf("read leases: %w", err)
	}
	var out []LeaseInFlight
	for _, l := range leases {
		if l.TaskID == id {
			out = append(out, LeaseInFlight{Kind: l.Kind, Subject: l.Subject, TakenAt: l.TakenAt})
		}
	}
	return out, nil
}

// timersOf returns the armed timers of task id, by due time, each with the failure it is tried again for.
func (s *Server) timersOf(ctx context.Context, id model.TaskID) ([]ArmedTimer, error) {
	timers, err := s.Source().ArmedTimers(ctx)
	if err != nil {
		return nil, fmt.Errorf("read armed timers: %w", err)
	}
	var out []ArmedTimer
	for _, tm := range timers {
		if tm.TaskID == id {
			out = append(out, ArmedTimer{ID: tm.ID, Kind: tm.Kind, DueAt: tm.DueAt, CreatedAt: tm.CreatedAt})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	failed, err := s.Source().TaskEventsOfType(ctx, id, model.EventTimerFailed)
	if err != nil {
		return nil, fmt.Errorf("read the failed timers: %w", err)
	}
	for i := range out {
		for _, ev := range failed {
			if ev.Attrs[model.AttrTimerID] == out[i].ID {
				out[i].Failure = ev.Detail
			}
		}
	}
	return out, nil
}
