package wire

import "time"

// StatsCauseRow is one recurring cost: the distinct tasks and their rate per 100 gated tasks, in the window and in
// the window before it; a rate is null without a gated task.
type StatsCauseRow struct {
	Key           string   `json:"key"`
	Tasks         int      `json:"tasks"`
	Rate          *float64 `json:"rate"`
	PreviousTasks int      `json:"previous_tasks"`
	PreviousRate  *float64 `json:"previous_rate"`
	// Status is regressed, improved, steady or too_little_data (SCENARIOS SF-90).
	Status string `json:"status"`
}

// StatsCauses is the answer of GET /api/v1/stats/causes: the recurring costs, most tasks first, at most 30.
type StatsCauses struct {
	Range   string    `json:"range"`
	Project string    `json:"project"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	// AnswersFrom is the oldest counted answer; absent while none is counted.
	AnswersFrom   *time.Time      `json:"answers_from,omitempty"`
	Gated         int             `json:"gated"`
	PreviousGated int             `json:"previous_gated"`
	Rows          []StatsCauseRow `json:"rows"`
}
