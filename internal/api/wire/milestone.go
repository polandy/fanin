package wire

import "time"

// Milestone is one increment of a project with its progress (SCENARIOS MS-1, MS-12).
type Milestone struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Title   string `json:"title"`
	Goal    string `json:"goal"`
	// State is planned, active, accepting, accepted or closed.
	State string `json:"state"`
	// Report is the latest acceptance report; Rounds counts the failed acceptance runs.
	Report string `json:"report,omitempty"`
	Rounds int    `json:"rounds"`
	// Retro is the retrospective written on close (SCENARIOS MS-13).
	Retro string `json:"retro,omitempty"`
	// Done and Total count the member tasks; Dropped the canceled ones, which leave the total.
	Done    int `json:"done"`
	Total   int `json:"total"`
	Dropped int `json:"dropped"`
	// PointsLeft weighs the open member tasks by size (S 1, M 2, L 4).
	PointsLeft int `json:"points_left"`
	// ForecastDays is the days the open points take at the recent throughput; -1 without any throughput.
	ForecastDays float64   `json:"forecast_days"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	ActivatedAt  time.Time `json:"activated_at,omitzero"`
	ClosedAt     time.Time `json:"closed_at,omitzero"`
}

// Milestones is the body of GET /api/v1/milestones.
type Milestones struct {
	Milestones []Milestone `json:"milestones"`
}

// MilestoneDetail is the body of GET /api/v1/milestones/{id}: the milestone and every task of it.
type MilestoneDetail struct {
	Milestone Milestone `json:"milestone"`
	Tasks     []Task    `json:"tasks"`
}

// MilestoneRequest is the body of POST /api/v1/milestones.
type MilestoneRequest struct {
	Project string `json:"project"`
	Title   string `json:"title"`
	Goal    string `json:"goal"`
}

// TaskMilestoneRequest is the body of POST /api/v1/tasks/{id}/milestone: Milestone moves the task ("" moves it
// out, absent leaves it) and Size sets its size class ("" leaves it).
type TaskMilestoneRequest struct {
	Milestone *string `json:"milestone,omitempty"`
	Size      string  `json:"size,omitempty"`
}
