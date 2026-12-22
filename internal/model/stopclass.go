package model

// StopClass is the autopilot class of a stop: which row of the class table it is (docs/dev/spec/autopilot.md).
type StopClass string

// The routine classes: fanin may close such a stop with the question's recommendation.
const (
	// StopClassTransient is a failed forge or store read a retry can clear.
	StopClassTransient StopClass = "transient"
	// StopClassBudget is a spent run budget.
	StopClassBudget StopClass = "budget"
	// StopClassWorker is a worker that ended without a result or was lost.
	StopClassWorker StopClass = "worker"
	// StopClassUndecided is a worker blocked on a decision of no owner-only class.
	StopClassUndecided StopClass = "undecided"
	// StopClassEnv is a broken environment.
	StopClassEnv StopClass = "env"
	// StopClassOwnRed is a CI red on the task's own tests.
	StopClassOwnRed StopClass = "own_red"
	// StopClassGate is a gate of a reported PR that could not be read or posted.
	StopClassGate StopClass = "gate"
	// StopClassScope is a scope question whose paths are safe to add.
	StopClassScope StopClass = "scope"
	// StopClassBlocker is a review blocker that needs a decision.
	StopClassBlocker StopClass = "blocker"
	// StopClassParked is a parked PR ceiling or fix-lane task.
	StopClassParked StopClass = "parked"
	// StopClassPane is a dialog or transcript question, which carries no class.
	StopClassPane StopClass = "pane"
	// StopClassFailed is a failed task whose cause is worker or transient.
	StopClassFailed StopClass = "failed"
)

// The owner-only classes: such a stop always waits for the owner.
const (
	// StopClassDeploy is a prod deploy.
	StopClassDeploy StopClass = "deploy"
	// StopClassRelease is a release.
	StopClassRelease StopClass = "release"
	// StopClassDelete is deleting data.
	StopClassDelete StopClass = "delete"
	// StopClassSecret is a secret or credential.
	StopClassSecret StopClass = "secret"
	// StopClassIrreversible is an irreversible step outside the worktree.
	StopClassIrreversible StopClass = "irreversible"
	// StopClassGuard is loosening a guard, CI or branch protection.
	StopClassGuard StopClass = "guard"
	// StopClassRework is throwing away work or redoing a task.
	StopClassRework StopClass = "rework"
	// StopClassProject is starting a new or a paused project.
	StopClassProject StopClass = "project"
	// StopClassApproval is approving a mockup, a plan or a milestone start.
	StopClassApproval StopClass = "approval"
	// StopClassHighImpact is a task the owner marked.
	StopClassHighImpact StopClass = "high-impact"
	// StopClassOther is a stop no row names.
	StopClassOther StopClass = "other"
)

// AllStopClasses lists every StopClass.
var AllStopClasses = []StopClass{StopClassTransient, StopClassBudget, StopClassWorker, StopClassUndecided,
	StopClassEnv, StopClassOwnRed, StopClassGate, StopClassScope, StopClassBlocker, StopClassParked, StopClassPane,
	StopClassFailed, StopClassDeploy, StopClassRelease, StopClassDelete, StopClassSecret, StopClassIrreversible,
	StopClassGuard, StopClassRework, StopClassProject, StopClassApproval, StopClassHighImpact, StopClassOther}
