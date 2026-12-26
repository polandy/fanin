package model

// StopCause says why a task stops for the owner; it is stored on the owner question (docs/dev/spec/autopilot.md).
type StopCause string

// The stop causes. StopOther is what no row of the autopilot class table names, so it is the owner's.
const (
	// StopTransient is a failed forge or store read, push or spawn that a retry can clear.
	StopTransient StopCause = "transient"
	// StopBudget is a spent run budget.
	StopBudget StopCause = "budget"
	// StopWorker is a worker that ended without a result, was lost, stalled or could not be driven.
	StopWorker StopCause = "worker"
	// StopUndecided is a worker blocked on a decision of no owner-only class.
	StopUndecided StopCause = "undecided"
	// StopEnv is a worker blocked on a broken environment.
	StopEnv StopCause = "env"
	// StopOwnRed is a CI that stays red on the task's own tests.
	StopOwnRed StopCause = "own_red"
	// StopGate is a gate of a reported PR that could not be read or posted.
	StopGate StopCause = "gate"
	// StopScope is a change outside the task's allowed_paths.
	StopScope StopCause = "scope"
	// StopBlocker is a review blocker that needs a decision.
	StopBlocker StopCause = "blocker"
	// StopParked is the parked PR ceiling or a parked fix-lane task.
	StopParked StopCause = "parked"
	// StopPane is a worker's dialog or transcript question, which carries no class.
	StopPane StopCause = "pane"
	// StopDeploy is a prod deploy.
	StopDeploy StopCause = "deploy"
	// StopRelease is a release.
	StopRelease StopCause = "release"
	// StopDelete is deleting data.
	StopDelete StopCause = "delete"
	// StopSecret is a secret or credential.
	StopSecret StopCause = "secret"
	// StopIrreversible is an irreversible step outside the worktree.
	StopIrreversible StopCause = "irreversible"
	// StopGuard is loosening a guard, CI or branch protection.
	StopGuard StopCause = "guard"
	// StopRework is throwing away merged or reviewed work.
	StopRework StopCause = "rework"
	// StopProject is starting a new or a paused project.
	StopProject StopCause = "project"
	// StopApproval is approving a mockup, a plan or a milestone start.
	StopApproval StopCause = "approval"
	// StopOther is every other cause.
	StopOther StopCause = "other"
)

// AllStopCauses lists every StopCause.
var AllStopCauses = []StopCause{StopTransient, StopBudget, StopWorker, StopUndecided, StopEnv, StopOwnRed, StopGate,
	StopScope, StopBlocker, StopParked, StopPane, StopDeploy, StopRelease, StopDelete, StopSecret, StopIrreversible,
	StopGuard, StopRework, StopProject, StopApproval, StopOther}

// ParseStopCause reads a stored stop cause; an unknown value is ErrUnknownValue.
func ParseStopCause(s string) (StopCause, error) {
	return parse("stop cause", s, AllStopCauses)
}

// StopCauseOf reads the cause a task_state recorded; ok is false when it recorded none.
func StopCauseOf(a Attrs) (cause StopCause, ok bool, err error) {
	if v, has := a[AttrStopCause]; has {
		cause, err = ParseStopCause(v)
		return cause, err == nil, err
	}
	if a[AttrRetryable] == AttrTrue {
		return StopTransient, true, nil
	}
	return "", false, nil
}

// TransientStop reports whether a task_state recorded a cause a retry can clear.
func TransientStop(a Attrs) bool {
	cause, ok, err := StopCauseOf(a)
	return err == nil && ok && cause == StopTransient
}
