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
			why, in, err := s.whyOf(r.Context(), model.TaskID(id))
			var view *wire.Gate
			if err == nil && in.Task.State == model.TaskGating {
				view, err = s.gateOf(r, in.Task.ID)
			}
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
				WriteJSON(w, http.StatusOK, out)
			}
		})
	}})
}

// whyOf names what holds task id (SCENARIOS BR-12) and returns the facts it read; a missing task is store.ErrNotFound.
func (s *Server) whyOf(ctx context.Context, id model.TaskID) (Why, WhyInput, error) {
	t, err := s.Source().Task(ctx, id)
	if err != nil {
		return Why{}, WhyInput{}, fmt.Errorf("read task %q: %w", id, err)
	}
	in := WhyInput{Task: t}
	if !t.State.Terminal() {
		if in, err = s.whyInput(ctx, t); err != nil {
			return Why{}, in, err
		}
	}
	why := WhyOf(in)
	if why.Code == WhyNoDriver {
		s.Logger().ErrorContext(ctx, whyNoDriverLog, "task_id", t.ID, "project", t.Project, "state", t.State)
	}
	return why, in, nil
}

// gateOf is the snapshot's gate object of task id (SCENARIOS ST-9), nil when the snapshot has none.
func (s *Server) gateOf(r *http.Request, id model.TaskID) (*wire.Gate, error) {
	snap, err := buildSnapshot(s, r, 0, DefaultDoneSince)
	if err != nil {
		return nil, fmt.Errorf("build the gate of task %q: %w", id, err)
	}
	if i := slices.IndexFunc(snap.Tasks, func(d wire.Task) bool { return d.ID == string(id) }); i >= 0 {
		return snap.Tasks[i].Gate, nil
	}
	return nil, nil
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
func (s *Server) whyInput(ctx context.Context, t model.Task) (WhyInput, error) {
	in := WhyInput{Task: t}
	f, err := s.readFacts(ctx, DefaultDoneSince)
	if err != nil {
		return in, err
	}
	snap := newSnapshot(s, 0)
	idx, err := s.taskSection(ctx, &snap, f)
	if err != nil {
		return in, err
	}
	if err := s.projectSection(ctx, &snap, f, idx); err != nil {
		return in, err
	}
	if i := slices.IndexFunc(snap.Tasks, func(d wire.Task) bool { return d.ID == string(t.ID) }); i >= 0 {
		dto := snap.Tasks[i]
		if w := dto.Waiting; w != nil {
			in.Waiting = &model.Waiting{Kind: model.WaitKind(w.Kind), Class: model.WaitClass(w.WaitKind),
				Short: w.Short, Text: w.Text, Root: model.TaskID(w.Root)}
		}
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
	if in.Leases, err = s.leasesOf(ctx, t.ID); err != nil {
		return in, err
	}
	in.Timers, err = s.timersOf(ctx, t.ID)
	return in, err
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

// timersOf returns the armed timers of task id, by due time.
func (s *Server) timersOf(ctx context.Context, id model.TaskID) ([]ArmedTimer, error) {
	timers, err := s.Source().ArmedTimers(ctx)
	if err != nil {
		return nil, fmt.Errorf("read armed timers: %w", err)
	}
	var out []ArmedTimer
	for _, tm := range timers {
		if tm.TaskID == id {
			out = append(out, ArmedTimer{Kind: tm.Kind, DueAt: tm.DueAt, CreatedAt: tm.CreatedAt})
		}
	}
	return out, nil
}
