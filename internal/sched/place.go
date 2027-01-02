package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// ErrPlacedElsewhere is an answer that would move a task off the host it must stay on (LD-14).
var ErrPlacedElsewhere = errors.New("sched: the placement answer moves a task off its kept host")

// Placer chooses the host of a task's next run and counts the starts (docs/dev/spec/placement.md, The seam). The loop
// calls it, so it answers from memory and the store and never asks a host. The spread answers.
type Placer interface {
	// Place answers for a start of task now. task.Host is the host the task must stay on, empty when it is free to go to
	// any host of p. It changes nothing: it is asked before the model pick and again right before the run is written.
	// An error beside an answer with a host is logged and the start proceeds; without a host it fails the step.
	Place(ctx context.Context, task model.Task, p config.Project) (Placement, error)
	// Started books run, written at at, on host. The step that got the binding answer calls it.
	Started(host string, run model.RunID, at time.Time)
}

// Placement is the answer for one start.
type Placement struct {
	// Host is where the run starts, by its written-out name; empty when the task may start nowhere now.
	Host string
	// Candidates are the hosts looked at, in the order of the project's list.
	Candidates []Candidate
}

// Candidate is one host of an answer.
type Candidate struct {
	Host string
	// Reason is why the host was not chosen.
	Reason PlaceReason
}

// PlaceReason is what speaks against a candidate; the zero value is nothing.
type PlaceReason struct {
	Kind PlaceReasonKind
	// Text is the detail for the owner: the missing label, the first line of a failed check, the kept host, the command.
	Text string
	// State is the health of a host that is PlaceNotUp.
	State model.HostState
	// Missing are the needs a PlaceLabel host does not have.
	Missing []string
}

// PlaceReasonKind is the kind of a PlaceReason.
type PlaceReasonKind string

// The reasons. PlaceNotBest is of a host the task may use but another takes; every other kind is of one it may not
// use now.
const (
	PlaceNotBest      PlaceReasonKind = "not_best"
	PlaceNotUp        PlaceReasonKind = "not_up"
	PlaceKept         PlaceReasonKind = "kept_elsewhere"
	PlaceLabel        PlaceReasonKind = "label_missing"
	PlaceCheckFailed  PlaceReasonKind = "host_check_failed"
	PlaceCheckUnknown PlaceReasonKind = "host_check_unknown"
	PlaceNoMirror     PlaceReasonKind = "no_mirror"
)

// place asks for the host of task's next run.
func (s *Admission) place(ctx context.Context, p config.Project, task model.Task) (Placement, error) {
	kept, err := s.d.keptHost(ctx, p, task)
	if err != nil {
		return Placement{}, err
	}
	task.Host = kept
	at, err := s.d.Placer.Place(ctx, task, p)
	if err == nil && kept != "" && at.Host != "" && at.Host != kept {
		at, err = Placement{}, fmt.Errorf("%w: kept %s, answered %s", ErrPlacedElsewhere, kept, at.Host)
	}
	if err != nil && at.Host == "" {
		return Placement{}, fmt.Errorf("sched: place task %s of project %s: %w", task.ID, p.Name, err)
	}
	if err != nil {
		s.logFor(p.Name, task.ID, "").WarnContext(ctx, "sched: the placement is incomplete, the start proceeds",
			"host", at.Host, "err", err)
	}
	return at, nil
}

// placeable reports whether ready task t has a host to start on, asked before its pick so that a task without one
// costs no picker call. A plan task runs its planner on the control host and is not placed.
func (s *Admission) placeable(ctx context.Context, p config.Project, t model.Task) (bool, error) {
	if t.Shape == model.ShapePlan {
		return true, nil
	}
	at, err := s.place(ctx, p, t)
	return err == nil && at.Host != "", err
}

// startableTask reports whether neither a hold nor the lack of a host keeps ready task t from its start.
func (s *Admission) startableTask(ctx context.Context, p config.Project, t model.Task,
	hold func(context.Context, config.Project, model.Task) (model.Hold, bool, error)) (bool, error) {
	held, err := s.heldBack(ctx, p, t, hold)
	if err != nil || held {
		return false, err
	}
	return s.placeable(ctx, p, t)
}
