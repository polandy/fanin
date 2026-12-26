package wire

// AutonomyLimits are the limits that hold for a scope; each is at least 1.
type AutonomyLimits struct {
	AnswersPerTask int `json:"answers_per_task"`
	ResumesPerTask int `json:"resumes_per_task"`
	NewTasksPerRun int `json:"new_tasks_per_run"`
	MergesPerRun   int `json:"merges_per_run"`
}

// Autonomy is the policy, autopilot or ask, and the limits of a scope.
type Autonomy struct {
	Policy string         `json:"policy"`
	Limits AutonomyLimits `json:"limits"`
}

// ProjectAutonomy is a project's value; Own says the project has a setting of its own.
type ProjectAutonomy struct {
	Project string         `json:"project"`
	Own     bool           `json:"own"`
	Policy  string         `json:"policy"`
	Limits  AutonomyLimits `json:"limits"`
}

// Settings is the answer of GET /api/v1/settings: the global value and the value of every project.
type Settings struct {
	Global   Autonomy          `json:"global"`
	Projects []ProjectAutonomy `json:"projects"`
}

// AutonomyLimitsChange names the limits to change; an absent one stays as it is.
type AutonomyLimitsChange struct {
	AnswersPerTask *int `json:"answers_per_task,omitempty"`
	ResumesPerTask *int `json:"resumes_per_task,omitempty"`
	NewTasksPerRun *int `json:"new_tasks_per_run,omitempty"`
	MergesPerRun   *int `json:"merges_per_run,omitempty"`
}

// AutonomyRequest is the body of PUT .../autonomy: only the keys it names change.
type AutonomyRequest struct {
	Policy *string               `json:"policy,omitempty"`
	Limits *AutonomyLimitsChange `json:"limits,omitempty"`
}
