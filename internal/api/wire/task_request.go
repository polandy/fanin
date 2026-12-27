package wire

// TaskRequest is the body of POST /api/v1/tasks: an owner task, an owner question or a goal to plan.
type TaskRequest struct {
	ID      string   `json:"id,omitempty"`
	Project string   `json:"project"`
	Task    string   `json:"task,omitempty"`
	Analyze string   `json:"analyze,omitempty"`
	Plan    string   `json:"plan,omitempty"`
	Model   string   `json:"model,omitempty"`
	Worker  string   `json:"worker,omitempty"`
	After   []string `json:"after,omitempty"`
	// AllowedPaths is the task's file scope for the fanin/scope status (SCENARIOS SC-1).
	AllowedPaths []string `json:"allowed_paths,omitempty"`
	// Lane names the task's lane in a serial_parallel lanes project; empty derives it from AllowedPaths (CH-65).
	Lane string `json:"lane,omitempty"`
	// Branch and PR name a pushed branch and its open PR to continue (SCENARIOS SP-17).
	Branch string `json:"branch,omitempty"`
	PR     int    `json:"pr,omitempty"`
	// Priority is high or normal; empty means normal (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
	// Labels and Upgrade feed the project's model rules (SCENARIOS MC-1).
	Labels  []string `json:"labels,omitempty"`
	Upgrade bool     `json:"upgrade,omitempty"`
	// FixFor names the task, PR or hold the new task fixes; it joins the fix lane (SCENARIOS CH-8).
	FixFor string `json:"fix_for,omitempty"`
	// FoundBy names who found the defect the task fixes: ci_main, gate_other, review_follow_up, acceptance, owner or
	// production; empty when unknown (SCENARIOS SF-100).
	FoundBy string `json:"found_by,omitempty"`
	// Force joins the fix lane with FixFor although an open lane task fixes the same cause (SCENARIOS CH-39).
	Force bool `json:"force,omitempty"`
	// Backlog files the task in the backlog instead of the queue (SCENARIOS CH-13).
	Backlog bool `json:"backlog,omitempty"`
	// Replaces names the failed or canceled task the new task supersedes (SCENARIOS OA-49).
	Replaces string `json:"replaces,omitempty"`
	// Milestone names the milestone the task joins and Size its size class S, M or L (SCENARIOS MS-4, MS-12).
	Milestone string `json:"milestone,omitempty"`
	Size      string `json:"size,omitempty"`
	// DryRun answers the TaskCheck of the request and queues nothing (SCENARIOS IN-27).
	DryRun bool `json:"dry_run,omitempty"`
	// AcceptWarnings queues the task despite its findings; intake.strict still refuses (SCENARIOS IN-26).
	AcceptWarnings bool `json:"accept_warnings,omitempty"`
}

// VerifyInitRequest is the body of POST /api/v1/projects/{p}/verify/init.
type VerifyInitRequest struct {
	// App names the app whose verify skill to write; empty takes it from verify_run.skill.
	App string `json:"app,omitempty"`
}

// TaskCheck is the answer of POST /api/v1/tasks/check: what intake would store for the request, nothing queued
// (SCENARIOS IN-24).
type TaskCheck struct {
	// Warnings are the thin-task findings and the default scope notice; empty when intake accepts the task.
	Warnings []IntakeWarning `json:"warnings"`
	// Lane is the lane the task would take in a serial_parallel lanes project; empty elsewhere.
	Lane string `json:"lane,omitempty"`
	// Strict is true when accept_warnings does not queue the findings: intake.strict or a weak worker kind.
	Strict bool `json:"strict,omitempty"`
	// WeakKind names the weak worker kind the task is not ready for; accept_warnings does not queue it.
	WeakKind string `json:"weak_kind,omitempty"`
	// Queues is true when the add queues the task without accept_warnings.
	Queues bool `json:"queues,omitempty"`
}

// PathList is one directory of a project's repo tree, the answer of GET /api/v1/projects/{p}/paths (SCENARIOS IN-25).
type PathList struct {
	// Prefix is the prefix the listing answers.
	Prefix string `json:"prefix"`
	// Entries are the directories (ending in "/") first, then the files, each sorted.
	Entries []PathEntry `json:"entries"`
	// Truncated is true when the directory has more entries than the answer carries.
	Truncated bool `json:"truncated"`
}

// PathEntry is one file or directory of a PathList.
type PathEntry struct {
	Path string `json:"path"`
	// Dir is true for a directory and Files counts the tracked files below it.
	Dir   bool `json:"dir,omitempty"`
	Files int  `json:"files,omitempty"`
}
