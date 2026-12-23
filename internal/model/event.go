package model

import "time"

// EventType names one entry of a task's append-only event log.
type EventType string

// The event types.
const (
	EventTaskCreated    EventType = "task_created"
	EventTaskState      EventType = "task_state"
	EventRunStarted     EventType = "run_started"
	EventRunState       EventType = "run_state"
	EventProgress       EventType = "progress"
	EventTokenUsage     EventType = "token_usage"
	EventResultReported EventType = "result_reported"
	// EventLateResult records a result of a run fanind had timed out or handed over; its detail is the kind (WD-10).
	EventLateResult  EventType = "late_result"
	EventGateVerdict EventType = "gate_verdict"
	// EventGateStarted records the start of a gate turn on a PR head; its detail is "#<pr> at <sha>" (GH-39).
	EventGateStarted EventType = "gate_started"
	// EventGateRefused records a gate read refused because the gating task has no stored PR (SCENARIOS GH-80).
	EventGateRefused      EventType = "gate_refused"
	EventQuestionAsked    EventType = "question_asked"
	EventQuestionAnswered EventType = "question_answered"
	EventHoldSet          EventType = "hold_set"
	EventHoldLifted       EventType = "hold_lifted"
	EventHookStarted      EventType = "hook_started"
	EventHookFinished     EventType = "hook_finished"
	EventHookFailed       EventType = "hook_failed"
	EventWorkerNudged     EventType = "worker_nudged"
	EventPROpened         EventType = "pr_opened"
	EventMerged           EventType = "merged"
	EventMergeHeld        EventType = "merge_held"
	EventOwnerGo          EventType = "owner_go"
	EventProjectPaused    EventType = "project_paused"
	EventProjectResumed   EventType = "project_resumed"
	EventPauseConsumed    EventType = "pause_consumed"
	EventNotified         EventType = "notified"
	EventNotifyFailed     EventType = "notify_failed"
	EventTaskCancelled    EventType = "task_cancelled"
	EventTaskResumed      EventType = "task_resumed"
	// EventAutoResumed records fanin queueing a task again by itself after its worker could not be reached (AW-50)
	// or stalled without a status (kind stall, AW-60); the detail names the cause.
	EventAutoResumed  EventType = "auto_resumed"
	EventTaskReleased EventType = "task_released"
	// EventMilestoneState records a milestone's move from one state to another; the detail says why (MS-1).
	EventMilestoneState EventType = "milestone_state"
	// EventTaskSuperseded records the replacement of a failed or canceled task by another (SCENARIOS OA-48).
	EventTaskSuperseded  EventType = "task_superseded"
	EventTaskPrioritized EventType = "task_prioritized"
	// EventTaskEdited records an edit of a never-started task; the detail names the changed fields (SCENARIOS IN-7).
	EventTaskEdited EventType = "task_edited"
	// EventTaskMoved records the owner's move of a task in its project's queue; the detail names the placement (OA-55).
	EventTaskMoved EventType = "task_moved"
	// EventTaskExpedited records the owner's expedite of a task into the fix lane (SCENARIOS OA-32).
	EventTaskExpedited EventType = "task_expedited"
	// EventFixDuplicate records a fix task held out of the fix lane because an open lane task fixes the same cause
	// (SCENARIOS CH-39).
	EventFixDuplicate EventType = "fix_duplicate"
	// EventFixQueued records a task joining the fix lane, once per task; the source attr names who queued it.
	EventFixQueued EventType = "fix_queued"
	// EventFixAdmitted records a lane task starting.
	EventFixAdmitted EventType = "fix_admitted"
	// EventFixBlocked records a ready lane task that a stop hold, a missing slot or an unreadable store keeps from
	// starting; the reason attr names the cause.
	EventFixBlocked EventType = "fix_blocked"
	// EventHoldPassed records an expedited fix-lane task starting past a ci hold, once per task (SCENARIOS MG-8).
	EventHoldPassed EventType = "hold_passed"
	// EventMergeAdmitted records a fix-lane merge that passed a ci hold of its project (SCENARIOS MG-19).
	EventMergeAdmitted EventType = "merge_admitted"
	// EventOwnerIntervened records an owner workaround, with its kind key in the kind attr (SCENARIOS OA-52).
	EventOwnerIntervened EventType = "owner_intervened"
	// EventScopeWidened records the owner adding globs to a live task's allowed_paths (SCENARIOS SC-3).
	EventScopeWidened   EventType = "scope_widened"
	EventGateRetried    EventType = "gate_retried"
	EventTaskMarkedDone EventType = "task_marked_done"
	// EventBreakerOpened records the red-cause breaker: a diagnosis run or a pause for a cause that came back
	// (SCENARIOS GH-33).
	EventBreakerOpened EventType = "breaker_opened"
	// EventTriaged records the triage of a run that failed its fix rounds; the class is the triage_class attr
	// (SCENARIOS TR-6).
	EventTriaged EventType = "triaged"
	// EventFixOrigin records on a fix task of a red base branch the merged PR and the commit that went red; its pr
	// attr is absent when the head names no PR (SCENARIOS UI-30).
	EventFixOrigin EventType = "fix_origin"
	// EventSharedRedOpened records on the fix task the ci hold a red cause shared by several PRs opened, or a cause
	// it folded into a standing one (SCENARIOS FX-3).
	EventSharedRedOpened EventType = "shared_red_opened"
	// EventSharedRedLifted records on the fix task the lift of a shared-red hold (SCENARIOS FX-3).
	EventSharedRedLifted EventType = "shared_red_lifted"
	// EventSharedRedUnreadable records on a PR task a red whose failed log was unreadable, so it counted toward no
	// shared red (SCENARIOS FX-3).
	EventSharedRedUnreadable EventType = "shared_red_unreadable"
	// EventConfirmationRequested records on a task a go or cancel that waits for the owner's confirmation (OA-68).
	EventConfirmationRequested EventType = "confirmation_requested"
	// EventConfirmationClosed records that a confirmation was approved, denied or expired; the detail names the
	// confirmation, the status and why (OA-68).
	EventConfirmationClosed EventType = "confirmation_closed"
	// EventVerifyMaintainSkipped records on a project a weekly verify-maintain task fanind could not queue; the detail
	// names the cause and the fix (SCENARIOS VF-29).
	EventVerifyMaintainSkipped EventType = "verify_maintain_skipped"
	// EventClashDetected records a clash between the yielding task's PR and an earlier one; the detail is the clash
	// key (SCENARIOS CH-34).
	EventClashDetected EventType = "clash_detected"
	// EventAutoAnswered records a stuck question fanin answered with its own recommendation; the detail names the
	// task and the option (SCENARIOS OA-23).
	EventAutoAnswered EventType = "auto_answered"
	// EventAutoRefused records an open question fanin left to the owner; the detail names the task, the question and
	// why, and the class attr its class (SCENARIOS OA-25, AU-2).
	EventAutoRefused    EventType = "auto_refused"
	EventReviewPosted   EventType = "review_posted"
	EventReviewFailed   EventType = "review_failed"
	EventReviewTimedOut EventType = "review_timed_out"
	// EventReviewResult records how a review run ended, for the metrics: its attrs carry verdict, round and head
	// (SCENARIOS EA-4).
	EventReviewResult EventType = "review_result"
	// EventReviewFinding records one finding of a posted review; its detail is the Finding as JSON (SCENARIOS QL-14).
	EventReviewFinding EventType = "review_finding"
	// EventArbiterRuled records one ruling of the arbiter on a task's blockers; its detail lists the rulings and the
	// downgrades it applied (SCENARIOS OC-32).
	EventArbiterRuled EventType = "arbiter_ruled"
	// EventReconciled records a repair of the reconciliation pass; its detail is the reason (SCENARIOS WD-8).
	EventReconciled EventType = "reconciled"
	// EventReconcileLoop records a repair that kept failing and went to the owner; its detail names the reason
	// (SCENARIOS WD-16).
	EventReconcileLoop EventType = "reconcile_loop"
	// EventSuspectTest records a test a worker found red outside its diff; its detail is the test (SCENARIOS BR-2).
	EventSuspectTest EventType = "suspect_test"
	// EventSuspectWait records a task paused on a suspect test until its fix task merges; its detail is the test
	// (SCENARIOS BR-6).
	EventSuspectWait EventType = "suspect_wait"
	// EventWorkerStopped records the stop signal of a worker's agent hooks; its detail is a StopDetail (AW-22).
	EventWorkerStopped EventType = "worker_stopped"
	// EventQuarantined records a store event the scheduler skipped after its handler failed too often; its detail
	// names the event and the last error (SCENARIOS FP-11).
	EventQuarantined EventType = "event_quarantined"
	// EventPermissionApproved records a permission prompt the project's allowlist approved; its detail is the tool and
	// its command or path (SCENARIOS PM-3).
	EventPermissionApproved EventType = "permission_approved"
	// EventPermissionAsked records a permission prompt the allowlist did not cover, which became an owner question; its
	// detail is the tool and its command or path (SCENARIOS PM-8). Counting it per task gives the dialog rate.
	EventPermissionAsked EventType = "permission_asked"
	// EventNothingOffTopic records a nothing result whose reason names none of the task's subject words; its detail
	// names the subject (SCENARIOS OC-46).
	EventNothingOffTopic EventType = "nothing_off_topic"
	// EventPickFallback records a pick the model made because the todo file did not parse (SCENARIOS PK-11).
	EventPickFallback EventType = "pick_fallback"
	// EventConfigReloaded records a config reload of fanind itself, so it has no project; its detail lists the
	// changed keys by class (SCENARIOS CR-1).
	EventConfigReloaded EventType = "config_reloaded"
	// EventCapacityChanged records a change of one host's slots or reachability, so it has no project; its attrs
	// carry host, slots and reachable (SCENARIOS SF-9).
	EventCapacityChanged EventType = "capacity_changed"
	// EventWorkerDecided records a routine question a worker decided itself through fanin_decide; its detail is the
	// question and the chosen option, and the task state stays as it was (SCENARIOS OA-40).
	EventWorkerDecided EventType = "worker_decided"
	// EventDecisionReviewed records the owner's confirm or overturn of a worker decision (SCENARIOS OA-42, OA-43).
	EventDecisionReviewed EventType = "decision_reviewed"
	// EventResourceKept records a dirty worktree the reaper keeps; its detail names the path (SCENARIOS SW-9).
	EventResourceKept EventType = "resource_kept"
	// EventWipBranchDeleted records an ended task's wip branch deleted on the forge (SW-21).
	EventWipBranchDeleted EventType = "wip_branch_deleted"
	// EventDrainStarted records that fanind went into drain for a restart, so it has no project (SCENARIOS RP-16).
	EventDrainStarted EventType = "drain_started"
	// EventActivityCut records an activity the drain deadline canceled; its detail names the lease kind and subject
	// (SCENARIOS RP-18).
	EventActivityCut EventType = "activity_cut"
	// EventDrainEnded records that a deploy drain ended: its detail says whether it expired (SCENARIOS DP-17).
	EventDrainEnded EventType = "drain_ended"
	// EventPlanRequeued records a plan run that ended because fanind stops; the task stays queued at its plan revision
	// and its detail names the revision (SCENARIOS PL-6).
	EventPlanRequeued EventType = "plan_requeued"
	// EventMergeRetried records a merge step started again after a backoff; its attrs carry attempt and reason
	// (SCENARIOS MG-22, RP-27).
	EventMergeRetried EventType = "merge_retried"
	// EventForgeRateLimited records a gate step deferred until a forge rate limit lifts; its detail names the wait
	// (SCENARIOS GH-35).
	EventForgeRateLimited EventType = "forge_rate_limited"
	// EventModelQuotaLimited records a run held or an agent deferred until the model's usage limit lifts; its detail
	// names the reset (SCENARIOS GH-65).
	EventModelQuotaLimited EventType = "model_quota_limited"
	// EventModelQuotaPlanned records a run start held because its runway is short or unknown; its detail names the
	// window and the reset (SCENARIOS QD-4, QD-5).
	EventModelQuotaPlanned EventType = "model_quota_planned"
	// EventModelQuotaFallback records a run moved to a quota_fallback candidate (SCENARIOS QD-6).
	EventModelQuotaFallback EventType = "model_quota_fallback"
	// EventModelQuotaWarning records a usage window past its warn_pct (SCENARIOS QD-8).
	EventModelQuotaWarning EventType = "model_quota_warning"
	// EventTokenOverBudget records a run past 3x or 6x the ledger median of its project, shape and model; its attrs
	// carry the level, the median and the tokens (SCENARIOS AW-61).
	EventTokenOverBudget EventType = "token_over_budget"
	// EventDeployWaiting records why the self-deploy waits; its attr reason is a DeployWait, its detail the
	// blockers (SCENARIOS DP-9).
	EventDeployWaiting EventType = "deploy_waiting"
	// EventDeployStarted records a self-deploy fanind triggered after a merge of its own project (SCENARIOS DP-8).
	EventDeployStarted EventType = "deploy_started"
	// EventDeployFailed records a self-deploy that failed or did not restart fanind (SCENARIOS DP-10, DP-11).
	EventDeployFailed EventType = "deploy_failed"
	// EventDeployed records the first start on the commit a self-deploy built (SCENARIOS DP-9).
	EventDeployed EventType = "deployed"
	// EventSlotWaitStarted records that a gate return of a gating task waits for a free slot; the wait ends at the
	// task's next state change (SCENARIOS CH-10, SF-29).
	EventSlotWaitStarted EventType = "slot_wait_started"
	// EventQueueWaiting records the dominant reason a queued task waits when it changes; its attr kind is a WaitKind
	// (SCENARIOS SF-31).
	EventQueueWaiting EventType = "queue_waiting"
	// EventRateExceeded records that one event type passed the configured rate, so it has no project; its detail
	// names the type, the count and the top source (SCENARIOS OB-25).
	EventRateExceeded EventType = "event_rate_exceeded"
	// EventForgeOutage records one step of a forge CI outage; its attr outage_step is an OutageStep (SCENARIOS GH-56).
	EventForgeOutage EventType = "forge_outage"
	// EventSuppressed records that the store's write budget dropped events of one limited type and task; its attrs
	// carry suppressed_type and dropped (SCENARIOS SQ-23).
	EventSuppressed EventType = "event_suppressed"
	// EventWorkSaved records what fanind saved and read of a paused run's branch after its worker stopped; its attr
	// commits counts the commits past the base, absent when unreadable (SCENARIOS AW-51).
	EventWorkSaved EventType = "work_saved"
)

// ResumeShip is the kind of a task_resumed whose next run only ships the branch as a PR (SCENARIOS AW-52).
const ResumeShip = "ship"

// AutoResumeStall is the kind of an auto_resumed after a run stalled without a status (SCENARIOS AW-60).
const AutoResumeStall = "stall"

// OutageStep is one step of a forge CI outage (SCENARIOS GH-56).
type OutageStep string

// AttrOutageStep is the OutageStep of a forge_outage.
const AttrOutageStep = "outage_step"

// The steps of a forge CI outage.
const (
	// OutageHeld is the merge hold the outage set.
	OutageHeld OutageStep = "held"
	// OutageDegraded is a status poll that did not report operational, or could not be read.
	OutageDegraded OutageStep = "degraded"
	// OutageRerun is the one rerun of the failed runs once the forge reported operational.
	OutageRerun OutageStep = "rerun"
	// OutageLifted is the merge hold lifted after the rerun.
	OutageLifted OutageStep = "lifted"
	// OutagePersisted is a startup_failure after the rerun: a broken gate for the owner.
	OutagePersisted OutageStep = "persisted"
)

// AllOutageSteps lists every OutageStep.
var AllOutageSteps = []OutageStep{OutageHeld, OutageDegraded, OutageRerun, OutageLifted, OutagePersisted}

// Daemon reports whether t is an event of fanind itself, one with no project (SCENARIOS CR-1).
func (t EventType) Daemon() bool {
	return t == EventConfigReloaded || t == EventCapacityChanged || t == EventDrainStarted ||
		t == EventDrainEnded || t == EventRateExceeded
}

// The details of a progress event that a worker's agent hooks sent (SCENARIOS AW-21, AW-22).
const (
	// ProgressHook is a tool call's heartbeat.
	ProgressHook = "hook"
	// ProgressStopRefused is a stop the hook refused because the run has no result; the worker goes on.
	ProgressStopRefused = "hook: stop refused, no result"
	// ProgressStallSparedPrefix leads the detail of the progress event a spared stall writes; the reason follows.
	ProgressStallSparedPrefix = "stall spared: "
	// ProgressStallSparedBG is the detail when the run's own background work, its pane output growing, spared it.
	ProgressStallSparedBG = ProgressStallSparedPrefix + "bg"
)

// DetailUnstalled is the detail of the run_state event that moves a stalled run back to working on a sign of work.
const DetailUnstalled = "progress"

// The details of a worker_stopped event: the turn ended with or without a result, or the session ended.
const (
	StopReported   = "stop: reported"
	StopNoResult   = "stop: no result"
	StopSessionEnd = "session end: "
)

// AllEventTypes lists every EventType.
var AllEventTypes = []EventType{
	EventTaskCreated, EventTaskState, EventRunStarted, EventRunState, EventProgress, EventTokenUsage,
	EventResultReported, EventGateVerdict, EventGateStarted, EventGateRefused, EventQuestionAsked, EventQuestionAnswered, EventHoldSet, EventHoldLifted,
	EventHookStarted, EventHookFinished, EventHookFailed, EventWorkerNudged, EventPROpened, EventMerged,
	EventMergeHeld, EventOwnerGo, EventProjectPaused, EventProjectResumed, EventPauseConsumed,
	EventNotified, EventNotifyFailed, EventTaskCancelled, EventTaskResumed, EventTaskReleased, EventTaskSuperseded, EventAutoResumed,
	EventTaskPrioritized, EventTaskMoved, EventTaskExpedited, EventGateRetried, EventTaskMarkedDone, EventReviewPosted, EventReviewFailed,
	EventReviewTimedOut, EventReconciled, EventReconcileLoop, EventSuspectTest, EventSuspectWait, EventWorkerStopped,
	EventQuarantined, EventLateResult, EventPickFallback, EventAutoAnswered, EventAutoRefused,
	EventPermissionApproved, EventPermissionAsked, EventReviewFinding, EventConfigReloaded, EventReviewResult, EventReviewRequested, EventWorkerDecided,
	EventDecisionReviewed, EventArbiterRuled, EventScopeWidened, EventCapacityChanged, EventResourceKept, EventWipBranchDeleted,
	EventDrainStarted, EventActivityCut, EventMilestoneState, EventBreakerOpened, EventMergeRetried, EventDeployWaiting,
	EventForgeRateLimited, EventForgeHoldStarted, EventForgeHoldLifted, EventModelQuotaLimited, EventModelQuotaPlanned, EventModelQuotaFallback, EventModelQuotaWarning, EventDeployStarted, EventDeployFailed, EventDeployed, EventSlotWaitStarted, EventQueueWaiting,
	EventClashDetected, EventFixDuplicate, EventHoldPassed, EventMergeAdmitted, EventPlanRequeued, EventPlanPathRepaired,
	EventOwnerIntervened, EventNothingOffTopic, EventDrainEnded, EventRateExceeded, EventForgeOutage,
	EventSuppressed, EventTaskEdited, EventWorkSaved, EventTriaged, EventFixOrigin,
	EventFixQueued, EventFixAdmitted, EventFixBlocked, EventSchedInvariantViolated, EventTokenOverBudget, EventBudgetExceeded,
	EventSharedRedOpened, EventSharedRedLifted, EventSharedRedUnreadable, EventVerifyMaintainSkipped, EventUndriven, EventDriven, EventGatePhase, EventConfirmationRequested, EventConfirmationClosed, EventSkippedPrecheck, EventCronMissed, EventStackChanged,
}

// The attrs of an event_suppressed (SCENARIOS SQ-23).
const (
	// AttrSuppressedType is the event type an event_suppressed dropped.
	AttrSuppressedType = "suppressed_type"
	// AttrDropped is how many events an event_suppressed counts as dropped since the one before for its type and task.
	AttrDropped = "dropped"
)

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
	EventPermissionApproved: EventClassObservation, EventPermissionAsked: EventClassState, EventReviewFinding: EventClassState,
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
}

// Class returns the class of t; a type missing from EventClasses is an observation.
func (t EventType) Class() EventClass {
	if c, ok := EventClasses[t]; ok {
		return c
	}
	return EventClassObservation
}

// ParseEventType reads a stored event type; an unknown value is ErrUnknownValue.
func ParseEventType(s string) (EventType, error) { return parse("event type", s, AllEventTypes) }

// Event is one entry of the event log; the store appends it in the transaction that changes the state.
type Event struct {
	Seq     int64
	Type    EventType
	Project string
	TaskID  TaskID
	// RunID is empty for task-level events.
	RunID RunID
	At    time.Time
	// Detail is a one-line summary for status and the rendered log.
	Detail string
	// From and To are the states a task_state event moves its task between; empty on other events.
	From, To TaskState
	// Actor is who the command that appended the event acted for: ActorOwner or a proxy user; empty for fanin's own.
	Actor string
	// Attrs are the typed attributes of the event; only the keys of its type are allowed (SCENARIOS EA-1).
	Attrs Attrs
}

// ReadyVerdictPrefix leads the detail of a gate_verdict that says a PR waits for the owner's go; the PR reference
// (`#<n>`), a colon and the verdict line follow.
const ReadyVerdictPrefix = "ready "
