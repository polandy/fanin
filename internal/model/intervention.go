package model

// The kind keys of an owner_intervened event, one per owner workaround (SCENARIOS OA-52).
const (
	// InterventionHoldAdd is a hold added by the owner.
	InterventionHoldAdd = "hold_add"
	// InterventionHoldLift is a hold lifted by the owner.
	InterventionHoldLift = "hold_lift"
	// InterventionHoldFix is the fix task of a hold changed by the owner.
	InterventionHoldFix = "hold_fix"
	// InterventionTaskResume is a stopped task resumed by the owner.
	InterventionTaskResume = "task_resume"
	// InterventionTaskCancelReplace is a task canceled with a replacement.
	InterventionTaskCancelReplace = "task_cancel_replace"
	// InterventionTaskScopeAdd is a live task's scope widened by the owner.
	InterventionTaskScopeAdd = "task_scope_add"
	// InterventionTaskExpedite is a task expedited into the fix lane by the owner.
	InterventionTaskExpedite = "task_expedite"
	// InterventionAnswerOffRecommendation is an owner answer that differs from the recommended option.
	InterventionAnswerOffRecommendation = "answer_off_recommendation"
)

// AllInterventionKinds lists every kind key of an owner_intervened event.
var AllInterventionKinds = []string{
	InterventionHoldAdd, InterventionHoldLift, InterventionHoldFix, InterventionTaskResume,
	InterventionTaskCancelReplace, InterventionTaskScopeAdd, InterventionTaskExpedite, InterventionAnswerOffRecommendation,
}
