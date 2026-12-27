package model

import "time"

// EventClass is how the store's write budget treats an event type (SCENARIOS SQ-22, SQ-24).
type EventClass string

// The event classes.
const (
	// EventClassState carries state a decision reads; the store never drops it.
	EventClassState EventClass = "state"
	// EventClassObservation records an observation; the store drops it over the budget.
	EventClassObservation EventClass = "observation"
)

// The write budget of the observation class, per event type, project and task (SCENARIOS SQ-22).
const (
	// ObservationEventLimit is how many events of one observation type and task the store appends per window.
	ObservationEventLimit = 120
	// EventBudgetWindow is the sliding window of the budget, on the injected clock.
	EventBudgetWindow = time.Minute
)

// EventClasses classifies every event type of AllEventTypes (SCENARIOS SQ-25).
var EventClasses = map[EventType]EventClass{
	EventTaskCreated: EventClassState, EventTaskState: EventClassState, EventRunStarted: EventClassState,
	EventRunState: EventClassState, EventProgress: EventClassObservation, EventTokenUsage: EventClassState,
	EventResultReported: EventClassState, EventGateVerdict: EventClassState, EventGateStarted: EventClassObservation,
	EventQuestionAsked: EventClassState, EventQuestionAnswered: EventClassState, EventHoldSet: EventClassState,
	EventHoldLifted: EventClassState, EventHookStarted: EventClassState, EventHookFinished: EventClassState,
	EventHookFailed: EventClassState, EventWorkerNudged: EventClassObservation, EventPROpened: EventClassState,
	EventMerged: EventClassState, EventMergeHeld: EventClassState, EventOwnerGo: EventClassState,
	EventProjectPaused: EventClassState, EventProjectResumed: EventClassState, EventPauseConsumed: EventClassState,
	EventNotified: EventClassObservation, EventNotifyFailed: EventClassObservation, EventTaskCancelled: EventClassState,
	EventTaskResumed: EventClassState, EventTaskReleased: EventClassState, EventTaskSuperseded: EventClassState,
	EventAutoResumed: EventClassState, EventTaskPrioritized: EventClassState, EventTaskMoved: EventClassState,
	EventTaskExpedited: EventClassState, EventTaskEdited: EventClassState,
	EventGateRefused: EventClassState, EventGateRetried: EventClassState, EventTaskMarkedDone: EventClassState, EventReviewPosted: EventClassState,
	EventReviewFailed: EventClassState, EventReviewTimedOut: EventClassState, EventReconciled: EventClassObservation,
	EventReconcileLoop: EventClassState, EventSuspectTest: EventClassState, EventSuspectWait: EventClassState,
	EventWorkerStopped: EventClassState, EventQuarantined: EventClassState, EventLateResult: EventClassState,
	EventPickFallback: EventClassState, EventAutoAnswered: EventClassState, EventAutoRefused: EventClassState,
	EventPermissionApproved: EventClassObservation, EventPermissionAsked: EventClassState,
	EventPermissionDenied: EventClassState, EventReviewFinding: EventClassState,
	EventConfigReloaded: EventClassState, EventReviewResult: EventClassState, EventReviewRequested: EventClassState, EventWorkerDecided: EventClassState,
	EventDecisionReviewed: EventClassState, EventArbiterRuled: EventClassState, EventScopeWidened: EventClassState,
	EventCapacityChanged: EventClassState, EventResourceKept: EventClassState, EventWipBranchDeleted: EventClassState, EventDrainStarted: EventClassState,
	EventActivityCut: EventClassState, EventMilestoneState: EventClassState, EventBreakerOpened: EventClassState,
	EventMergeRetried: EventClassState, EventDeployWaiting: EventClassState,
	EventForgeRateLimited: EventClassObservation, EventForgeHoldStarted: EventClassObservation, EventForgeHoldLifted: EventClassObservation, EventModelQuotaLimited: EventClassObservation, EventModelQuotaPlanned: EventClassObservation,
	EventModelQuotaFallback: EventClassObservation, EventModelQuotaWarning: EventClassObservation, EventTokenOverBudget: EventClassState, EventDeployStarted: EventClassState,
	EventDeployFailed: EventClassState, EventDeployed: EventClassState, EventSlotWaitStarted: EventClassState,
	EventQueueWaiting: EventClassObservation, EventClashDetected: EventClassState, EventFixDuplicate: EventClassState,
	EventHoldPassed: EventClassState, EventMergeAdmitted: EventClassState, EventPlanRequeued: EventClassState, EventPlanPathRepaired: EventClassState, EventOwnerIntervened: EventClassState,
	EventNothingOffTopic: EventClassState, EventDrainEnded: EventClassState, EventRateExceeded: EventClassState,
	EventForgeOutage: EventClassState, EventSuppressed: EventClassState, EventWorkSaved: EventClassState,
	EventTriaged: EventClassState, EventFixOrigin: EventClassState,
	EventFixQueued: EventClassState, EventFixAdmitted: EventClassState, EventFixBlocked: EventClassState,
	EventSchedInvariantViolated: EventClassState,
	EventBudgetExceeded:         EventClassState,
	EventSharedRedOpened:        EventClassState, EventSharedRedLifted: EventClassState, EventSharedRedUnreadable: EventClassState,
	EventConfirmationRequested: EventClassState, EventConfirmationClosed: EventClassState,
	EventVerifyMaintainSkipped: EventClassState, EventSkippedPrecheck: EventClassState, EventCronMissed: EventClassState,
	EventUndriven: EventClassState, EventDriven: EventClassState, EventGatePhase: EventClassState, EventStackChanged: EventClassState,
	EventHostState: EventClassState, EventHostHeld: EventClassState, EventHostLoad: EventClassState,
	EventSalvageEnded: EventClassState,
	EventGoCarried:    EventClassState, EventGoEnded: EventClassState,
	EventBaseMerged:     EventClassState,
	EventGreenDiscarded: EventClassState,
	EventTimerFailed:    EventClassState,
	EventOwnerSentBack:  EventClassState,
	EventMergeCalled:    EventClassState, EventSentBackDelivered: EventClassState,
	EventMergeCallFailed: EventClassState,
}

// Class returns the class of t; a type missing from EventClasses is an observation.
func (t EventType) Class() EventClass {
	if c, ok := EventClasses[t]; ok {
		return c
	}
	return EventClassObservation
}
