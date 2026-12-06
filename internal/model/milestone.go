package model

import (
	"fmt"
	"slices"
	"time"
)

// MilestoneID identifies a milestone: "<project>-m<n>".
type MilestoneID string

// MilestoneState is where a milestone stands in its increment (see SCENARIOS MS-1).
type MilestoneState string

// The milestone states.
const (
	MilestonePlanned   MilestoneState = "planned"
	MilestoneActive    MilestoneState = "active"
	MilestoneAccepting MilestoneState = "accepting"
	MilestoneAccepted  MilestoneState = "accepted"
	MilestoneClosed    MilestoneState = "closed"
)

// AllMilestoneStates lists every MilestoneState.
var AllMilestoneStates = []MilestoneState{MilestonePlanned, MilestoneActive, MilestoneAccepting, MilestoneAccepted,
	MilestoneClosed}

// ParseMilestoneState reads a stored milestone state; an unknown value is ErrUnknownValue.
func ParseMilestoneState(s string) (MilestoneState, error) {
	return parse("milestone state", s, AllMilestoneStates)
}

// OpenMilestoneStates are the states of a project's one open milestone: at most one per project (MS-2).
var OpenMilestoneStates = []MilestoneState{MilestoneActive, MilestoneAccepting, MilestoneAccepted}

// Open reports whether s is the project's one open milestone's state.
func (s MilestoneState) Open() bool { return slices.Contains(OpenMilestoneStates, s) }

var milestoneTransitions = map[MilestoneState][]MilestoneState{
	MilestonePlanned:   {MilestoneActive, MilestoneClosed},
	MilestoneActive:    {MilestoneAccepting, MilestoneClosed},
	MilestoneAccepting: {MilestoneActive, MilestoneAccepted, MilestoneClosed},
	MilestoneAccepted:  {MilestoneClosed},
}

// CanTransition returns nil when the table allows s -> to, else an error wrapping ErrTransition.
func (s MilestoneState) CanTransition(to MilestoneState) error {
	if slices.Contains(milestoneTransitions[s], to) {
		return nil
	}
	return fmt.Errorf("%w: milestone %q -> %q; allowed from %q: %v", ErrTransition, s, to, s, milestoneTransitions[s])
}

// Size is a task's size class; a forecast weighs a task by it (see SCENARIOS MS-12).
type Size string

// The size classes; an unset size weighs as SizeM.
const (
	SizeS Size = "S"
	SizeM Size = "M"
	SizeL Size = "L"
)

// AllSizes lists every Size.
var AllSizes = []Size{SizeS, SizeM, SizeL}

// ParseSize reads a size class; an unknown value is ErrUnknownValue.
func ParseSize(s string) (Size, error) { return parse("size", s, AllSizes) }

// Points weighs a size class for the forecast: S 1, M 2, L 4; an unset size is M.
func (s Size) Points() int {
	switch s {
	case SizeS:
		return 1
	case SizeL:
		return 4
	}
	return 2
}

// The labels of the tasks fanin queues for a milestone; they are no member work and count in no progress.
const (
	// LabelMilestoneStart marks the decision task that asks the owner to start a milestone (MS-3).
	LabelMilestoneStart = "milestone-start"
	// LabelMilestoneAcceptance marks the acceptance test task of a milestone (MS-5).
	LabelMilestoneAcceptance = "milestone-acceptance"
	// LabelMilestoneAccept marks the decision task that asks the owner to approve the report and the release (MS-7).
	LabelMilestoneAccept = "milestone-accept"
	// LabelMilestoneRelease marks the release task of a milestone; its PR never merges without the owner's go (MS-8).
	LabelMilestoneRelease = "milestone-release"
)

// MilestoneLabels lists the labels of fanin's own milestone tasks.
var MilestoneLabels = []string{LabelMilestoneStart, LabelMilestoneAcceptance, LabelMilestoneAccept,
	LabelMilestoneRelease}

// MilestoneRole returns the milestone label of a task fanin queued for its milestone, or "" for a member task.
func MilestoneRole(t Task) string {
	for _, l := range t.Labels {
		if slices.Contains(MilestoneLabels, l) {
			return l
		}
	}
	return ""
}

// Milestone is one increment of a project: a goal, a bounded set of tasks, an acceptance test and a release.
type Milestone struct {
	ID      MilestoneID
	Project string
	Title   string
	// Goal is one paragraph: what the increment delivers.
	Goal  string
	State MilestoneState
	// Report is the latest acceptance report (a path or link with its summary); empty until one passed or failed.
	Report string
	// Rounds counts the acceptance runs that failed (see SCENARIOS MS-6).
	Rounds int
	// Retro is the retrospective fanin writes on close: CI runs per PR, fix rounds, blockers (MS-13).
	Retro     string
	CreatedAt time.Time
	UpdatedAt time.Time
	// ActivatedAt is when the owner approved the start; zero while planned.
	ActivatedAt time.Time
	ClosedAt    time.Time
}

// MilestoneProgress is a milestone's member work: done of total, the size points left and the forecast.
type MilestoneProgress struct {
	Done, Total int
	// Dropped counts canceled member tasks; they leave the total (see SCENARIOS MS-10).
	Dropped int
	// PointsLeft weighs the open member tasks by size.
	PointsLeft int
	// ForecastDays is the days the open points take at the recent throughput; -1 without any throughput.
	ForecastDays float64
}

// Progress counts the member tasks of a milestone; tasks fanin queued for it (MilestoneRole) are not members.
func Progress(tasks []Task) MilestoneProgress {
	var p MilestoneProgress
	for _, t := range tasks {
		if MilestoneRole(t) != "" {
			continue
		}
		switch t.State {
		case TaskCanceled:
			p.Dropped++
			continue
		case TaskDone:
			p.Done++
		default:
			p.PointsLeft += t.Size.Points()
		}
		p.Total++
	}
	p.ForecastDays = -1
	return p
}

// Complete reports whether every member task is done or dropped and at least one is done (see SCENARIOS MS-5).
func (p MilestoneProgress) Complete() bool { return p.Total > 0 && p.Done == p.Total }

// Forecast sets ForecastDays from pointsPerDay, the project's recent throughput; 0 leaves it -1 (no forecast).
func (p MilestoneProgress) Forecast(pointsPerDay float64) MilestoneProgress {
	switch {
	case p.PointsLeft == 0:
		p.ForecastDays = 0
	case pointsPerDay > 0:
		p.ForecastDays = float64(p.PointsLeft) / pointsPerDay
	default:
		p.ForecastDays = -1
	}
	return p
}
