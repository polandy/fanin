package model

// TriageClass is the kind of failure a triage run names (SCENARIOS TR-1, TR-6).
type TriageClass string

// The triage classes; TriageFailed is a triage that gave no class.
const (
	// TriageBrief is a task text that is wrong or ambiguous.
	TriageBrief TriageClass = "brief"
	// TriageEnvironment is tooling, secrets, the host or the forge.
	TriageEnvironment TriageClass = "environment"
	// TriageFlaky is a nondeterministic test or CI.
	TriageFlaky TriageClass = "flaky"
	// TriageCapability is a model that could not do the task.
	TriageCapability TriageClass = "capability"
	// TriageFailed is a triage run that failed, timed out or answered no class; today's path goes on.
	TriageFailed TriageClass = "failed"
)

// AllTriageClasses lists every TriageClass a triaged event may record.
var AllTriageClasses = []TriageClass{TriageBrief, TriageEnvironment, TriageFlaky, TriageCapability, TriageFailed}
