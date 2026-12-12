package wire

import "time"

// TaskEdit is one edit of a never-started task: who made it, the fields it changed and their values before it
// (SCENARIOS IN-7).
type TaskEdit struct {
	Seq    int64     `json:"seq"`
	At     time.Time `json:"at"`
	Actor  string    `json:"actor"`
	Fields []string  `json:"fields"`
	Before EditText  `json:"before"`
}

// EditText is the editable part of a task: text, title, model, priority and waits (SCENARIOS IN-7).
type EditText struct {
	Title    string   `json:"title"`
	Text     string   `json:"text"`
	Model    string   `json:"model"`
	Priority string   `json:"priority"`
	After    []string `json:"after"`
}

// EditedTask is the answer of PATCH /api/v1/tasks/{id}: the task as written, the fields the edit changed (none when
// it changed nothing) and the intake warnings on its text (SCENARIOS IN-7, IN-10).
type EditedTask struct {
	Task     Task     `json:"task"`
	Fields   []string `json:"fields"`
	Warnings []string `json:"warnings"`
}
