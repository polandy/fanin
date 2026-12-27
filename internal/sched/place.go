package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
)

// ErrPlacedElsewhere is an answer that would move a task off the host it must stay on (LD-14).
var ErrPlacedElsewhere = errors.New("sched: the placement answer moves a task off its kept host")

// Placer chooses the host of a task's next run and counts the starts (docs/dev/spec/placement.md, The seam). The loop
// calls it, so it answers from memory and the store and never asks a host. Without one the spread answers.
type Placer interface {
	// Place answers for a start of task now. task.Host is the host the task must stay on, empty when it is free to go to
	// any host of p. It changes nothing: it is asked before the model pick and again right before the run is written.
	// An error beside an answer with a host is logged and the start proceeds; without a host it fails the step.
	Place(ctx context.Context, task model.Task, p config.Project, class hostload.Class) (Placement, error)
	// Started books run, written at at, on host. The step that got the binding answer calls it.
	Started(host string, run model.RunID, at time.Time)
}

// Placement is the answer for one start.
type Placement struct {
	// Host is where the run starts, by its written-out name; empty when the task may start nowhere now.
	Host string
	// Candidates are the hosts looked at, in the order of the project's list.
	Candidates []Candidate
	// WouldHold is set when the start proceeds only because no hold is in force: Host is full or unknown.
	WouldHold bool
}

// Candidate is one host of an answer.
type Candidate struct {
	Host string
	// Reason is why the host was not chosen, or, with Placement.WouldHold, what the chosen one would be held for.
	Reason PlaceReason
}

// PlaceReason is what speaks against a candidate; the zero value is nothing.
type PlaceReason struct {
	Kind PlaceReasonKind
	// Text is the detail for the owner: the missing label, the first line of a failed check, the kept host, the command.
	Text string
	// Verdict is the judge's for PlaceFull and PlaceUnknown: measure, value and limit, or why nothing is known.
	Verdict hostload.Verdict
	// State is the health of a host that is PlaceNotUp.
	State model.HostState
	// Missing are the needs a PlaceLabel host does not have.
	Missing []string
	// Ahead counts the waiting tasks of top-ranked projects that a PlaceFull host serves first (LD-18).
	Ahead int
}

// PlaceReasonKind is the kind of a PlaceReason.
type PlaceReasonKind string

// The reasons. PlaceFull, PlaceUnknown and PlaceNotBest are of a host the task may use; every other kind is of one it
// may not use now, in every mode of placement.load.
const (
	PlaceFull         PlaceReasonKind = "full"
	PlaceUnknown      PlaceReasonKind = "unknown"
	PlaceNotBest      PlaceReasonKind = "not_best"
	PlaceNotUp        PlaceReasonKind = "not_up"
	PlaceKept         PlaceReasonKind = "kept_elsewhere"
	PlaceLabel        PlaceReasonKind = "label_missing"
	PlaceCheckFailed  PlaceReasonKind = "host_check_failed"
	PlaceCheckUnknown PlaceReasonKind = "host_check_unknown"
	PlaceNoMirror     PlaceReasonKind = "no_mirror"
)

// placeOff is placement.load off: the kept host, else the project's, whatever its load.
type placeOff struct{}

func (placeOff) Place(_ context.Context, task model.Task, p config.Project, _ hostload.Class) (Placement, error) {
	host := cmp.Or(task.Host, hostName(p))
	return Placement{Host: host, Candidates: []Candidate{{Host: host}}}, nil
}

func (placeOff) Started(string, model.RunID, time.Time) {}

// LoadWatch judges the host a Placer chose by its load. Like the Placer it answers from memory and the store.
type LoadWatch interface {
	// Watch is at, the answer for a start of task now, with WouldHold and the candidate's reason set when the load of
	// at.Host speaks against it; while Holds, such an answer names no host. picking are the classes of the other starts
	// on at.Host that wait for their picker, charged like booked ones. An error leaves at as it was.
	Watch(ctx context.Context, task model.Task, p config.Project, class hostload.Class, at Placement,
		picking []hostload.Class) (Placement, error)
	// Holds reports whether an answer can lose its host to the load (placement.load enforce).
	Holds() bool
	// Choose is which of hosts, those a new task may start on, takes a start of class by its load; picking holds the
	// classes of the starts per host that still wait for their picker. An empty host leaves the choice to the caller: no load is read,
	// or no host has a reading.
	Choose(ctx context.Context, hosts []string, picking map[string][]hostload.Class, class hostload.Class) (LoadChoice, error)
	// Started is Placer.Started.
	Started(host string, run model.RunID, at time.Time)
}

// LoadChoice is the host with the lowest load, and why each other one was not chosen.
type LoadChoice struct {
	Host   string
	Others map[string]PlaceReason
}

// LoadReason is the reason of a host that v holds: full, or unknown.
func LoadReason(host string, v hostload.Verdict) PlaceReason {
	switch {
	case v.State == model.HostLoadUnknown && v.Measure == model.HostMeasureReading && v.Value > 0:
		return PlaceReason{Kind: PlaceUnknown, Verdict: v, Text: fmt.Sprintf("host %s has given no load reading for %s",
			host, ageWords(time.Duration(v.Value*float64(time.Second))))}
	case v.State == model.HostLoadUnknown:
		return PlaceReason{Kind: PlaceUnknown, Verdict: v, Text: fmt.Sprintf("host %s has no usable load reading: %s", host, v.Words())}
	}
	return PlaceReason{Kind: PlaceFull, Verdict: v, Text: fmt.Sprintf("host %s is full (%s)", host, v.Words())}
}

// ageWords is the age of a reading for the owner: whole minutes from one minute on, else seconds.
func ageWords(age time.Duration) string {
	if age >= time.Minute {
		return fmt.Sprintf("%d min", int(age/time.Minute))
	}
	return fmt.Sprintf("%d s", int(age/time.Second))
}

// watched is a Placer whose answers loads judges.
type watched struct {
	Placer
	loads LoadWatch
	// picks are the classes of the starts on a host that wait for their picker, but that of except; nil counts none.
	picks func(host string, except model.TaskID) []hostload.Class
}

func (w watched) Place(ctx context.Context, task model.Task, p config.Project, class hostload.Class) (Placement, error) {
	at, err := w.Placer.Place(ctx, task, p, class)
	if err != nil || at.Host == "" {
		return at, err
	}
	var picking []hostload.Class
	if w.picks != nil {
		picking = w.picks(at.Host, task.ID)
	}
	return w.loads.Watch(ctx, task, p, class, at, picking)
}

// picksOn are the classes of the starts on host that wait for their picker, that of except left out.
func (s *Admission) picksOn(host string, except model.TaskID) []hostload.Class {
	var out []hostload.Class
	for _, id := range slices.Sorted(maps.Keys(s.picking)) {
		if r := s.picking[id]; id != except && r.host == host {
			out = append(out, cmp.Or(r.class, hostload.ClassOrdinary))
		}
	}
	return out
}

// loadHolds reports whether the load can leave a start without a host.
func (d *Deps) loadHolds() bool { return d.Loads != nil && d.Loads.Holds() }

func (w watched) Started(host string, run model.RunID, at time.Time) {
	w.Placer.Started(host, run, at)
	w.loads.Started(host, run, at)
}

// place asks for the host of task's next run.
func (s *Admission) place(ctx context.Context, p config.Project, task model.Task) (Placement, error) {
	kept, err := s.d.keptHost(ctx, p, task)
	if err != nil {
		return Placement{}, err
	}
	class, err := s.placeClass(ctx, task)
	if err != nil {
		return Placement{}, err
	}
	task.Host = kept
	at, err := s.d.Placer.Place(ctx, task, p, class)
	if err == nil && kept != "" && at.Host != "" && at.Host != kept {
		at, err = Placement{}, fmt.Errorf("%w: kept %s, answered %s", ErrPlacedElsewhere, kept, at.Host)
	}
	if at.Host != "" {
		full, ferr := s.kindFull(ctx, s.kindOf(p, task), task.ID)
		if ferr != nil {
			return Placement{}, ferr
		}
		if full.Kind != "" {
			return Placement{Candidates: []Candidate{{Host: at.Host, Reason: full}}}, nil
		}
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

// placeClass is how a start of task meets the limits of a host.
func (s *Admission) placeClass(ctx context.Context, task model.Task) (hostload.Class, error) {
	now, err := s.host.startNows(ctx)
	switch {
	case err != nil:
		return "", err
	case now[task.ID]:
		return hostload.ClassStartNow, nil
	case task.FixLane || task.HighPassesLimits():
		return hostload.ClassPriority, nil
	}
	return hostload.ClassOrdinary, nil
}

// placeable reports whether ready task t has a host to start on, asked before its pick so that a task without one
// costs no picker call.
func (s *Admission) placeable(ctx context.Context, p config.Project, t model.Task) (bool, error) {
	at, err := s.startPlace(ctx, p, t)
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
