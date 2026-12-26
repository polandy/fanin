package owner

import (
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// ClassProject is what Classify reads of the task's project.
type ClassProject struct {
	// GuardPaths are the project's quality.guard_paths.
	GuardPaths []string
	// SharedPaths are the project's scope_shared_paths, which no widening may loosen (SCENARIOS SC-35).
	SharedPaths []string
}

// Classification is the row of the class table a stop falls in (docs/dev/spec/autopilot.md).
type Classification struct {
	Class model.StopClass
	// Routine is true when fanin may close the stop itself; false means it waits for the owner.
	Routine bool
	// Answers are the options fanin may pick on a routine stop, only when recommended; none for a pane stop.
	Answers []string
}

// causeClasses maps each owner-only cause to its class.
var causeClasses = map[model.StopCause]model.StopClass{
	model.StopDeploy: model.StopClassDeploy, model.StopRelease: model.StopClassRelease,
	model.StopDelete: model.StopClassDelete, model.StopSecret: model.StopClassSecret,
	model.StopIrreversible: model.StopClassIrreversible, model.StopGuard: model.StopClassGuard,
	model.StopRework: model.StopClassRework, model.StopProject: model.StopClassProject,
	model.StopApproval: model.StopClassApproval,
}

// kindClasses maps each question kind that is the owner's whatever its cause to its class.
var kindClasses = map[model.QuestionKind]model.StopClass{
	model.QuestionMockup: model.StopClassApproval, model.QuestionPlan: model.StopClassApproval,
	model.QuestionMilestone: model.StopClassApproval, model.QuestionPermission: model.StopClassGuard,
	model.QuestionStalled: model.StopClassProject,
}

// labelClasses maps the HighImpactLabels that name a class of their own; the rest are StopClassHighImpact.
var labelClasses = map[string]model.StopClass{
	"release": model.StopClassRelease, "secrets": model.StopClassSecret, "deletion": model.StopClassDelete,
	"deploy": model.StopClassDeploy,
}

// neverPicked maps each recommended option fanin never picks to its class.
var neverPicked = map[model.QuestionKind]map[string]model.StopClass{
	model.QuestionStuck: {
		StuckLiftCIHold: model.StopClassGuard, StuckMarkDone: model.StopClassGuard,
		StuckCancel: model.StopClassRework, StuckRelease: model.StopClassRework,
		StuckReleaseDependents: model.StopClassRework,
	},
	model.QuestionBlocker: {model.BlockerAccept: model.StopClassGuard},
}

// stuckRows are the routine rows of a stuck question on a paused or needs_owner task, by its cause.
var stuckRows = map[model.StopCause]Classification{
	model.StopTransient: routine(model.StopClassTransient, StuckResume, StuckRetryGate),
	model.StopBudget:    routine(model.StopClassBudget, StuckResume),
	model.StopWorker:    routine(model.StopClassWorker, StuckResume),
	model.StopUndecided: routine(model.StopClassUndecided, StuckResume),
	model.StopEnv:       routine(model.StopClassEnv, StuckResume),
	model.StopOwnRed:    routine(model.StopClassOwnRed, StuckResume),
	model.StopGate:      routine(model.StopClassGate, StuckRetryGate),
}

// failedCauses are the causes of a failed task fanin resumes.
var failedCauses = []model.StopCause{model.StopWorker, model.StopTransient}

func routine(class model.StopClass, answers ...string) Classification {
	return Classification{Class: class, Routine: true, Answers: answers}
}

func ownerOnly(class model.StopClass) Classification { return Classification{Class: class} }

// Classify returns the class of the stop q of task. The owner-only rows are checked first, and a stop no routine
// row matches is the owner's (see SCENARIOS AU-2, AU-4).
func Classify(q model.OwnerQuestion, task model.Task, p ClassProject) Classification {
	if class, ok := ownerClass(q, task, p); ok {
		return ownerOnly(class)
	}
	switch q.Kind {
	case model.QuestionStuck:
		return classifyStuck(q.Cause, task.State)
	case model.QuestionScope:
		if q.Cause == model.StopScope {
			return routine(model.StopClassScope, model.ScopeWiden)
		}
	case model.QuestionBlocker:
		if q.Cause == model.StopBlocker {
			return routine(model.StopClassBlocker, model.BlockerFix)
		}
	case model.QuestionParked:
		if q.Cause == model.StopParked {
			return routine(model.StopClassParked, recommended(q))
		}
	case model.QuestionDialog, model.QuestionTranscript:
		if q.Cause == model.StopPane {
			return routine(model.StopClassPane)
		}
	}
	return ownerOnly(model.StopClassOther)
}

// ownerClass returns the class of the owner-only row q matches, if any.
func ownerClass(q model.OwnerQuestion, task model.Task, p ClassProject) (model.StopClass, bool) {
	if class, ok := causeClasses[q.Cause]; ok {
		return class, true
	}
	if class, ok := kindClasses[q.Kind]; ok {
		return class, true
	}
	for _, l := range task.Labels {
		if class, ok := labelClasses[l]; ok {
			return class, true
		}
	}
	if slices.ContainsFunc(task.Labels, func(l string) bool { return slices.Contains(HighImpactLabels, l) }) {
		return model.StopClassHighImpact, true
	}
	if class, ok := neverPicked[q.Kind][recommended(q)]; ok {
		return class, true
	}
	if q.Kind == model.QuestionScope && !safeToWiden(q.WidenPaths, p) {
		return model.StopClassGuard, true
	}
	return "", false
}

func classifyStuck(cause model.StopCause, state model.TaskState) Classification {
	switch {
	case state == model.TaskFailed && slices.Contains(failedCauses, cause):
		return routine(model.StopClassFailed, StuckResume)
	case slices.Contains(autoStates, state):
		if row, ok := stuckRows[cause]; ok {
			return row
		}
	}
	return ownerOnly(model.StopClassOther)
}

// safeToWiden is the path part of the SC-4 rule: exact files, none protected, a guard path or shared.
func safeToWiden(paths []string, p ClassProject) bool {
	return len(paths) > 0 && len(scope.Protected(p.GuardPaths, paths)) == 0 &&
		len(scope.Held(p.SharedPaths, paths)) == 0 &&
		!slices.ContainsFunc(paths, func(p string) bool { return !scope.ExactFile(p) })
}

// recommended is the label of q's recommended option, or "" when q has none.
func recommended(q model.OwnerQuestion) string {
	if q.Recommended < 0 || q.Recommended >= len(q.Options) {
		return ""
	}
	return q.Options[q.Recommended].Label
}
