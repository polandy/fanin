package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// PlaceEndpointFull is a start whose endpoint, or its picker's, holds max_sessions runs (LD-34).
const PlaceEndpointFull PlaceReasonKind = "endpoint_full"

// ErrEndpointFull is a triage that did not run since its endpoint has no free session (LD-37).
var ErrEndpointFull = errors.New("sched: no free session on the endpoint")

// liveRunsAt are the live runs of every project read when the store's WriteCount was writes.
type liveRunsAt struct {
	writes uint64
	read   bool
	runs   []store.LiveRun
}

// sessionRuns returns the live runs of every project, kept as long as a view; the result is read-only.
func (s *Admission) sessionRuns(ctx context.Context) ([]store.LiveRun, error) {
	writes := s.d.Store.WriteCount()
	if s.live.read && s.live.writes == writes {
		return s.live.runs, nil
	}
	runs, err := s.d.Store.LiveRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: count the sessions of the endpoints: %w", err)
	}
	s.live = liveRunsAt{writes: writes, read: true, runs: runs}
	return runs, nil
}

// kindOf is the worker kind of task's next run: its quota fallback's, its own or the project's.
func (s *Admission) kindOf(p config.Project, task model.Task) string {
	kind, _ := s.host.fallbackOf(task.ID, cmp.Or(task.WorkerKind, p.WorkerKind))
	return kind
}

// kindFull is why no run of kind starts now: its endpoint holds max_sessions runs. What except holds is not counted, as
// its next run replaces it. The zero reason when one may start, and for a kind without an endpoint.
func (s *Admission) kindFull(ctx context.Context, kind string, except model.TaskID) (PlaceReason, error) {
	e := s.d.Config.WorkerKinds[kind].Endpoint
	if e == nil {
		return PlaceReason{}, nil
	}
	used, err := s.sessions(ctx, e.Server(), except)
	if err != nil {
		return PlaceReason{}, err
	}
	if used < e.Sessions() {
		return PlaceReason{}, nil
	}
	text := fmt.Sprintf("the endpoint of kind %s has no free session (%d in use, limit %d)", kind, used, e.Sessions())
	return PlaceReason{Kind: PlaceEndpointFull, Text: text}, nil
}

// sessions counts what holds a session of server: the live runs of every project, the picks and plans in flight, each
// with the run it is for as one, and the triages. A picker or planner dies with fanind, so only the runs outlive it.
func (s *Admission) sessions(ctx context.Context, server string, except model.TaskID) (int, error) {
	runs, err := s.sessionRuns(ctx)
	if err != nil {
		return 0, err
	}
	on := func(kind string) bool {
		e := s.d.Config.WorkerKinds[kind].Endpoint
		return e != nil && e.Server() == server
	}
	n := 0
	for _, r := range runs {
		kind := r.Kind
		if p, ok := s.d.Config.Project(r.Project); ok {
			kind = cmp.Or(kind, p.WorkerKind)
		}
		if r.Task != except && on(kind) {
			n++
		}
	}
	for id, r := range s.picking {
		if id != except && slices.ContainsFunc(r.kinds, on) {
			n++
		}
	}
	for _, a := range s.host.inflightLeases() {
		if a.lease.Kind == model.LeaseTriage && on(s.d.Config.Picker.Kind) {
			n++
		}
	}
	return n, nil
}

// pickKinds are the kinds a start of task in its pick holds a session of: the picker's and the run's.
func (s *Admission) pickKinds(p config.Project, task model.Task) []string {
	return []string{s.d.Config.Picker.Kind, s.kindOf(p, task)}
}

// asksPicker reports whether the start of task may ask the picker first.
func asksPicker(task model.Task) bool { return !task.OwnerTask && task.Shape != model.ShapePlan }

// needsSession reports whether the start of task can wait for an endpoint.
func (s *Admission) needsSession(p config.Project, task model.Task) bool {
	return s.d.Config.WorkerKinds[s.kindOf(p, task)].Endpoint != nil ||
		asksPicker(task) && s.d.Config.WorkerKinds[s.d.Config.Picker.Kind].Endpoint != nil
}

// startPlace is place for the whole start of ready task: its picker needs a session too, and a plan task, which is not
// placed, needs one only for a planner run.
func (s *Admission) startPlace(ctx context.Context, p config.Project, task model.Task) (Placement, error) {
	kind, at := s.d.Config.Picker.Kind, oneHost(config.HostLocal, PlaceReason{})
	if task.Shape == model.ShapePlan {
		if !s.needsSession(p, task) {
			return at, nil
		}
		runs, err := s.runsPlanner(ctx, task)
		if err != nil || !runs {
			return at, err
		}
		kind = cmp.Or(task.WorkerKind, p.WorkerKind)
	} else {
		var err error
		if at, err = s.place(ctx, p, task); err != nil || at.Host == "" || !asksPicker(task) {
			return at, err
		}
	}
	full, err := s.kindFull(ctx, kind, task.ID)
	if err != nil {
		return Placement{}, err
	}
	if full.Kind != "" {
		return Placement{Candidates: []Candidate{{Host: at.Host, Reason: full}}}, nil
	}
	return at, nil
}

// runsPlanner reports whether the next step of plan task runs its planner: no plan yet, or feedback on the latest one.
func (s *Admission) runsPlanner(ctx context.Context, task model.Task) (bool, error) {
	latest, err := s.d.Store.LatestPlan(ctx, task.ID)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: read the plan of task %s: %w", task.ID, err)
	}
	q, err := s.d.Store.Question(ctx, latest.QuestionID)
	if err != nil {
		return false, fmt.Errorf("sched: read question %s of task %s: %w", latest.QuestionID, task.ID, err)
	}
	return !q.AnsweredAt.IsZero() && q.Answer != PlanApprove && q.Answer != PlanDrop, nil
}
