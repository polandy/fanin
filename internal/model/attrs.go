package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

// ErrInvalidAttrs is an attrs map with a key its event type does not allow or a value its key does not allow.
var ErrInvalidAttrs = errors.New("model: invalid event attrs")

// Attrs are the typed attributes of an event: the machine-readable reasons the metrics layer reads, where Detail
// stays the text for people (SCENARIOS EA-1). Numbers are decimal strings.
type Attrs map[string]string

// The attrs keys.
const (
	// AttrVerdict is the verdict of a gate_verdict (green or red) or a review_result.
	AttrVerdict = "verdict"
	// AttrReason is the reason of a red gate_verdict, a stall, a rollover or a task_state paused at its run limit.
	AttrReason = "reason"
	// AttrRound is the review round of a review_result, counted from 1.
	AttrRound = "round"
	// AttrHead is the PR head commit a review_result is for, the head a merged event merged or an owner_go binds to.
	AttrHead = "head"
	// AttrReviewKind is what a review_result's review read, a ReviewKind (SCENARIOS OC-88).
	AttrReviewKind = "review_kind"
	// AttrEarlierHead is the head a review_result's fix-diff, new-part or carried review built on.
	AttrEarlierHead = "earlier_head"
	// AttrDecisionsKey is the key of the PR's decisions a review_result's review saw (review.DecisionsKey).
	AttrDecisionsKey = "decisions_key"
	// AttrFallback says why a review after a ready one read the whole PR.
	AttrFallback = "fallback"
	// AttrBaseBranch is the PR's base branch a review_result's review saw.
	AttrBaseBranch = "base_branch"
	// AttrMergeBase is the merge base of the head with the base a review_result's review read the PR from.
	AttrMergeBase = "merge_base"
	// AttrSource is who queued a fix_queued task: ci, owner or expedite.
	AttrSource = "source"
	// AttrKind is the kind of a nudge or the class of a question.
	AttrKind = "kind"
	// AttrClass is the StopClass of a question_asked, question_answered, auto_answered or auto_refused event.
	AttrClass = "class"
	// AttrEffort is the reasoning effort level an effort nudge raised the run to.
	AttrEffort = "effort"
	// AttrStopCause is the StopCause of a task_state into an owner wait.
	AttrStopCause = "stop_cause"
	// AttrRetryable marked a transient cause on events written before AttrStopCause; it is only read.
	AttrRetryable = "retryable"
	// AttrResume marks a task_state into an owner wait whose recommended answer is resume; its value is AttrTrue.
	AttrResume = "resume"
	// AttrMergeGivenUp marks a task_state into needs_owner whose merge fanind gave up; its value is AttrTrue.
	AttrMergeGivenUp = "merge_given_up"
	// AttrTriageClass is the class of a triaged event (SCENARIOS TR-6).
	AttrTriageClass = "triage_class"
	// AttrAdoptBranch is the head branch of a PR the task's run reported that is not the task's own; it marks the owner wait that offers to adopt it.
	AttrAdoptBranch = "adopt_branch"
	// AttrAdoptPR is the number of that PR.
	AttrAdoptPR = "adopt_pr"
	// AttrQuestion is the ID of the question a question_asked event opened, a question_answered event
	// closed or an auto_refused event left open.
	AttrQuestion = "question"
	// AttrRule is the widening rule that refused a worker's scope question (SCENARIOS SC-46).
	AttrRule = "rule"
	// AttrDescriptionRefused marks the progress event of a done_pr refused for its PR description; its value is the
	// PR head refused, or true without one (SCENARIOS AW-66).
	AttrDescriptionRefused = "description_refused"
	// AttrReportDropped marks the progress event of a report that was not stored (SCENARIOS SC-54).
	AttrReportDropped = "report_dropped"
	// AttrInheritedFrom marks a task_expedited copied from the superseded task it names (SCENARIOS OA-103).
	AttrInheritedFrom = "inherited_from"
	// AttrPermissionMode is the permission mode a run_started run starts in; a run without it ran auto (SCENARIOS PM-18).
	AttrPermissionMode = "permission_mode"
	// AttrTaskRevision is the task revision a question_asked event was raised at.
	AttrTaskRevision = "task_revision"
	// AttrAnsweredBy is who answered a question.
	AttrAnsweredBy = "answered_by"
	// AttrArbiter marks a question_asked raised from an arbiter ruling; its value is AttrTrue.
	AttrArbiter = "arbiter"
	// AttrArbiterAgreed says whether an owner answer to an arbiter question matched the recommended option.
	AttrArbiterAgreed = "arbiter_agreed"
	// AttrRunState is the state a run_state event moves its run to.
	AttrRunState = "state"
	// AttrHost is the host of a capacity_changed, host_state, host_held or host_load.
	AttrHost = "host"
	// AttrSlots is the slot count of a host in a capacity_changed; zero is allowed.
	AttrSlots = "slots"
	// AttrReachable says whether the host of a capacity_changed could be reached (true or false).
	AttrReachable = "reachable"
	// AttrReady marks a gate_verdict that says a PR waits for the owner's go; its value is AttrTrue.
	AttrReady = "ready"
	// AttrPR is the PR number of a ready gate_verdict, a merged event or a late result.
	AttrPR = "pr"
	// AttrSummary is the summary line of a ready gate_verdict.
	AttrSummary = "summary"
	// AttrHoldKind is the HoldKind of a hold_set or hold_lifted.
	AttrHoldKind = "hold_kind"
	// AttrHoldID is the id of the hold a hold_set or hold_lifted is about.
	AttrHoldID = "hold_id"
	// AttrVerifyStep is the verify step a progress event starts.
	AttrVerifyStep = "verify_step"
	// AttrVerifyOutcome is the outcome a verify run ends in, on its progress event.
	AttrVerifyOutcome = "verify_outcome"
	// AttrMilestone is the milestone a milestone_state is about.
	AttrMilestone = "milestone"
	// AttrMilestoneState is the state a milestone_state moves its milestone to.
	AttrMilestoneState = "milestone_state"
	// AttrWaitedS is how many seconds a self-deploy waited: since the merge on deploy_started, since the trigger on
	// deployed.
	AttrWaitedS = "waited_s"
	// AttrMerges is how many merges a deploy_started covers; a retry covers none.
	AttrMerges = "merges"
	// AttrFrom is the commit fanind ran when a self-deploy was triggered, or the PR head before a move.
	AttrFrom = "from"
	// AttrSinceMergeS is how many seconds a deployed commit took from the merge to the start.
	AttrSinceMergeS = "since_merge_s"
	// AttrAttempt is the attempt of a merge_retried, counted from 1.
	AttrAttempt = "attempt"
	// AttrCommits is how many commits past the base a work_saved found.
	AttrCommits = "commits"
	// AttrNote is the clash note a clash_detected event carries for the next run of its task.
	AttrNote = "note"
)

// AttrTrue is the value of a flag attr.
const AttrTrue = "true"

// GateReason says why a gate_verdict is red.
type GateReason string

// The reasons of a red gate_verdict.
const (
	ReasonCIRed          GateReason = "ci_red"
	ReasonReviewNotReady GateReason = "review_not_ready"
	ReasonBehind         GateReason = "behind"
	ReasonConflict       GateReason = "conflict"
	ReasonChecksPending  GateReason = "checks_pending"
	// ReasonClosed is a PR that is not open or aims at the wrong base.
	ReasonClosed GateReason = "closed"
	// ReasonGuardedPath is a green PR whose diff loosens a quality.guard_paths file (SCENARIOS QL-6).
	ReasonGuardedPath GateReason = "guarded_path"
	// ReasonVerifyFailed is a head whose verify run failed or has not posted its status (SCENARIOS VF-10).
	ReasonVerifyFailed GateReason = "verify_failed"
)

// AllGateReasons lists every GateReason.
var AllGateReasons = []GateReason{ReasonCIRed, ReasonReviewNotReady, ReasonBehind, ReasonConflict,
	ReasonChecksPending, ReasonClosed, ReasonGuardedPath, ReasonVerifyFailed, ReasonLearned, ReasonTimingFix,
	ReasonLearnModifiesCode}

// ReviewFailed is the verdict of a review_result whose review run failed or timed out.
const ReviewFailed ReviewVerdict = "failed"

// AllReviewResults lists every verdict of a review_result.
var AllReviewResults = []ReviewVerdict{ReviewReady, ReviewNotReady, ReviewFailed}

// ReviewKind is what a posted review read (SCENARIOS OC-88).
type ReviewKind string

// The review kinds.
const (
	// ReviewWhole read the whole PR.
	ReviewWhole ReviewKind = "whole"
	// ReviewFixDiff read the diff of a fix push after a not-ready review (OC-16).
	ReviewFixDiff ReviewKind = "fix_diff"
	// ReviewNewPart read what is new since a ready review (OC-86).
	ReviewNewPart ReviewKind = "new_part"
	// ReviewCarried ran nothing: a base merge carried the ready review of its first parent (ADR-0002).
	ReviewCarried ReviewKind = "carried"
	// ReviewSkipped ran nothing: the PR changes only review_skip_paths (OC-17).
	ReviewSkipped ReviewKind = "skipped"
)

// AllReviewKinds lists every ReviewKind.
var AllReviewKinds = []ReviewKind{ReviewWhole, ReviewFixDiff, ReviewNewPart, ReviewCarried, ReviewSkipped}

// AllNudgeKinds lists every NudgeKind.
var AllNudgeKinds = []NudgeKind{NudgeKindFix, NudgeKindReview, NudgeKindStall, NudgeKindContinue, NudgeKindVerifyRed, NudgeKindConflict, NudgeKindSecure, NudgeKindRegate, NudgeKindCIFixed, NudgeKindPushed,
	NudgeKindLate, NudgeKindCompact, NudgeKindDiagnosis, NudgeKindClash, NudgeKindScope, NudgeKindVerify, NudgeKindHygiene, NudgeKindQuota, NudgeKindEffort, NudgeKindHeadMoved, NudgeKindNoPush}

// MergeRetryReason says why a merge step started again (SCENARIOS MG-22, RP-27).
type MergeRetryReason string

// The merge retry reasons.
const (
	// RetryPreGoLease is a pre-go check that ran past its lease.
	RetryPreGoLease MergeRetryReason = "pre_go_lease"
	// RetryMergeLease is a merge that ran past its lease.
	RetryMergeLease MergeRetryReason = "merge_lease"
	// RetryStoreError is a store error inside the merge.
	RetryStoreError MergeRetryReason = "store_error"
)

// AllMergeRetryReasons lists every MergeRetryReason.
var AllMergeRetryReasons = []MergeRetryReason{RetryPreGoLease, RetryMergeLease, RetryStoreError}

// RolloverReason says why a run was handed over to a fresh run.
type RolloverReason string

// The rollover reasons.
const (
	RolloverTokenBudget RolloverReason = "token_budget"
	RolloverContextFull RolloverReason = "context_full"
	RolloverFixBudget   RolloverReason = "fix_budget"
	RolloverWallTime    RolloverReason = "wall_time"
	RolloverStall       RolloverReason = "stall"
	RolloverTimeout     RolloverReason = "timeout"
	RolloverDiagnosis   RolloverReason = "diagnosis"
	// RolloverArbiter is a fresh worker after the arbiter ruled on a stuck review (SCENARIOS OC-33).
	RolloverArbiter RolloverReason = "arbiter"
	// RolloverLost is a fresh worker after the pass found the run's pane gone (SCENARIOS WD-25).
	RolloverLost RolloverReason = "lost"
	// RolloverClash is a fresh worker for a finished run whose PR clashes with another task's (SCENARIOS CH-36).
	RolloverClash RolloverReason = "clash"
	// RolloverCacheCold is a gate red after a wait past the prompt cache TTL, continued in a fresh run (AW-64).
	RolloverCacheCold RolloverReason = "cache_cold"
)

// AllRolloverReasons lists every RolloverReason.
var AllRolloverReasons = []RolloverReason{RolloverTokenBudget, RolloverContextFull, RolloverFixBudget,
	RolloverWallTime, RolloverStall, RolloverTimeout, RolloverDiagnosis, RolloverArbiter, RolloverLost, RolloverClash,
	RolloverCacheCold}

// Answerer is who answered a question, in the attrs vocabulary.
type Answerer string

// The answerers.
const (
	AnswererOwner        Answerer = "owner"
	AnswererOrchestrator Answerer = "orchestrator"
	AnswererAuto         Answerer = "auto"
)

// Answerer maps who closed a question onto the attrs vocabulary: an answer typed in the worker's pane is the
// orchestrator's, fanin's own close is automatic.
func (b AnsweredBy) Answerer() Answerer {
	switch b {
	case AnsweredByOwner:
		return AnswererOwner
	case AnsweredByPane:
		return AnswererOrchestrator
	}
	return AnswererAuto
}

// attrSpec is what one attrs key accepts: a fixed list of values, or any positive integer, or any non-empty text.
type attrSpec struct {
	values  []string
	integer bool
	// zero lets an integer be 0.
	zero bool
}

func valueSet[T ~string](all []T) attrSpec {
	out := make([]string, len(all))
	for i, v := range all {
		out[i] = string(v)
	}
	return attrSpec{values: out}
}

func (s attrSpec) check(v string) error {
	switch {
	case s.integer:
		min := 1
		if s.zero {
			min = 0
		}
		if n, err := strconv.Atoi(v); err != nil || n < min {
			return fmt.Errorf("value %q; use a whole number of %d or more", v, min)
		}
	case s.values != nil:
		if !slices.Contains(s.values, v) {
			return fmt.Errorf("value %q; use one of %v", v, s.values)
		}
	case v == "":
		return errors.New("empty value; give a non-empty one")
	}
	return nil
}

var (
	verdictSpec     = valueSet([]Verdict{VerdictGreen, VerdictRed})
	reviewSpec      = valueSet(AllReviewResults)
	holdSpec        = map[string]attrSpec{AttrHoldKind: valueSet(AllHoldKinds), AttrHoldID: {}, AttrReason: {}}
	waitSpec        = valueSet(AllDeployWaits)
	countSpec       = attrSpec{integer: true, zero: true}
	runReasonValues = append(slices.Clone(valueSet(AllStallReasons).values), valueSet(AllRolloverReasons).values...)
)

// attrSchema lists the attrs keys of every event type that carries any.
var attrSchema = map[EventType]map[string]attrSpec{
	EventGateVerdict: {AttrVerdict: verdictSpec, AttrReason: valueSet(AllGateReasons),
		AttrReady: {values: []string{AttrTrue}}, AttrPR: {integer: true}, AttrSummary: {}, AttrGate: {}, AttrRepo: {},
		AttrHead: {}, AttrRed: {}, AttrCause: {}, AttrRepeat: {values: []string{AttrTrue}}, AttrBaseConflict: {values: []string{AttrTrue}}, AttrReviewer: {}, AttrDescription: {}, AttrRedCause: valueSet(AllRedCauses)},
	EventStackChanged: {AttrKind: valueSet(AllStackSteps), AttrHead: {}, AttrNote: {}}, EventClashDetected: {AttrNote: {}}, EventTaskExpedited: {AttrStartNow: {values: []string{AttrTrue}}, AttrInheritedFrom: {}},
	EventHoldSet: holdSpec, EventHoldLifted: holdSpec,
	EventProgress: {AttrVerifyStep: {}, AttrVerifyOutcome: {}, AttrDescriptionRefused: {},
		AttrReportDropped: {values: []string{AttrTrue}}},
	EventReviewResult: {AttrVerdict: reviewSpec, AttrRound: {integer: true}, AttrHead: {}, AttrFailedFacts: {},
		AttrReviewKind: valueSet(AllReviewKinds), AttrEarlierHead: {}, AttrDecisionsKey: {}, AttrFallback: {},
		AttrBaseBranch: {}, AttrMergeBase: {}},
	EventReviewRequested: {AttrHead: {}, AttrReason: {values: AllReviewRequests}},
	EventTriaged:         {AttrTriageClass: valueSet(AllTriageClasses), AttrHead: {}},
	EventSuspectTest:     {AttrHoldID: {}},
	EventFixOrigin:       {AttrPR: {integer: true}, AttrHead: {}}, EventSharedRedOpened: {AttrHoldID: {}, AttrCause: {}},
	EventSharedRedLifted: {AttrHoldID: {}, AttrReason: {}}, EventSharedRedUnreadable: {AttrPR: {integer: true}, AttrHead: {}},
	EventLateResult: {AttrPR: {integer: true}}, EventForgeRateLimited: {AttrPR: {integer: true}, AttrCutMerge: {values: []string{"own", "outside"}}},
	EventFixQueued: {AttrSource: valueSet(AllFixSources)}, EventFixBlocked: {AttrReason: valueSet(AllFixBlockReasons)},
	EventSchedInvariantViolated: {AttrKind: valueSet(AllInvariantKinds)}, EventTokenOverBudget: {AttrBudgetLevel: {values: AllBudgetLevels}, AttrBudgetMedian: {integer: true}, AttrBudgetTokens: {integer: true}},
	EventBaseMerged: {AttrFrom: {}, AttrHead: {}}, EventGateStarted: {AttrFrom: {}},
	EventMerged: {AttrHead: {}, AttrPR: {integer: true}, AttrDiffLines: countSpec}, EventOwnerGo: {AttrHead: {}}, EventGoCarried: {AttrFrom: {}, AttrHead: {}}, EventGoEnded: {AttrFrom: {}, AttrHead: {}}, EventForgeOutage: {AttrOutageStep: valueSet(AllOutageSteps), AttrHead: {}}, EventBudgetExceeded: {AttrBudgetPhase: valueSet(AllBudgetPhases), AttrBudgetSeconds: {integer: true}, AttrBudgetSince: {}},
	EventOwnerSentBack: {AttrHead: {}}, EventSentBackDelivered: {AttrHead: {}},
	EventMergeCalled: {AttrHead: {}}, EventMergeCallFailed: {AttrHead: {}},
	EventWorkerNudged: {AttrKind: valueSet(AllNudgeKinds), AttrEffort: {}, AttrHead: {}},
	EventRunStarted:   {AttrPermissionMode: valueSet(PermissionModes)},
	EventRunState: {AttrHead: {}, AttrReason: {values: runReasonValues}, AttrRunState: valueSet(AllRunStates),
		AttrRunFrom: valueSet(AllRunStates)},
	EventTaskState: {AttrStopCause: valueSet(AllStopCauses), AttrRetryable: {values: []string{AttrTrue}}, AttrResume: {values: []string{AttrTrue}}, AttrCause: {},
		AttrReason: valueSet(AllRolloverReasons), AttrAdoptBranch: {}, AttrAdoptPR: {integer: true}, AttrMergeGivenUp: {values: []string{AttrTrue}}},
	EventQueueWaiting: {AttrKind: valueSet(AllWaitKinds)}, EventSuppressed: {AttrSuppressedType: {}, AttrDropped: {integer: true}},
	EventOwnerIntervened: {AttrKind: {values: AllInterventionKinds}},
	EventWorkSaved:       {AttrCommits: countSpec}, EventTaskResumed: {AttrKind: {values: []string{ResumeShip}}},
	EventAutoAnswered: autoAnsweredSpec, EventAutoRefused: autoRefusedSpec,
	EventAutoResumed:  {AttrKind: {values: []string{AutoResumeStall}}},
	EventMergeRetried: {AttrAttempt: {integer: true}, AttrReason: valueSet(AllMergeRetryReasons)},
	EventCapacityChanged: {AttrHost: {}, AttrSlots: {integer: true, zero: true},
		AttrReachable: {values: []string{"true", "false"}}},
	EventMilestoneState: {AttrMilestone: {}, AttrMilestoneState: valueSet(AllMilestoneStates)}, EventDeployWaiting: {AttrReason: waitSpec},
	EventDeployStarted: {AttrReason: waitSpec, AttrWaitedS: countSpec, AttrMerges: countSpec, AttrFrom: {}},
	EventDeployFailed:  {AttrReason: valueSet([]DeployFailure{FailCommand, FailNotRestarted}), AttrFrom: {}},
	EventDeployed: {AttrReason: waitSpec, AttrFrom: {}, AttrHead: {}, AttrWaitedS: countSpec,
		AttrSinceMergeS: countSpec},
	EventQuestionAsked: {AttrKind: valueSet([]QuestionClass{QuestionReal, QuestionArtefact}), AttrQuestion: {},
		AttrTaskRevision: {integer: true, zero: true}, AttrArbiter: {values: []string{AttrTrue}},
		AttrClass: valueSet(AllStopClasses)},
	EventQuestionAnswered: {
		AttrKind:          valueSet([]QuestionClass{QuestionReal, QuestionArtefact}),
		AttrAnsweredBy:    valueSet([]Answerer{AnswererOwner, AnswererOrchestrator, AnswererAuto}),
		AttrArbiterAgreed: {values: []string{AttrTrue, "false"}},
		AttrCause:         {}, AttrAnswer: {}, AttrRule: {}, AttrClass: valueSet(AllStopClasses),
		AttrQuestion: {},
	},
}

// Validate checks every key and value of a against the schema of event type t; a type without attrs takes none.
func (a Attrs) Validate(t EventType) error {
	spec := attrSchema[t]
	for _, k := range slices.Sorted(maps.Keys(a)) {
		ks, ok := spec[k]
		if !ok {
			return fmt.Errorf("%w: %s event has no key %q; use one of %v", ErrInvalidAttrs, t, k,
				slices.Sorted(maps.Keys(spec)))
		}
		if err := ks.check(a[k]); err != nil {
			return fmt.Errorf("%w: %s event key %q: %w", ErrInvalidAttrs, t, k, err)
		}
	}
	return nil
}

// Encode validates a for event type t and returns it as JSON with sorted keys; no attrs encode as "".
func (a Attrs) Encode(t EventType) (string, error) {
	if err := a.Validate(t); err != nil {
		return "", err
	}
	if len(a) == 0 {
		return "", nil
	}
	b, err := json.Marshal(map[string]string(a))
	if err != nil {
		return "", fmt.Errorf("model: encode %s attrs: %w", t, err)
	}
	return string(b), nil
}

// ParseAttrs reads stored attrs of event type t; "" is nil, and unreadable or disallowed attrs are ErrInvalidAttrs.
func ParseAttrs(t EventType, raw string) (Attrs, error) {
	if raw == "" {
		return nil, nil
	}
	var a Attrs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, fmt.Errorf("%w: %s event attrs %q: %w", ErrInvalidAttrs, t, raw, err)
	}
	if err := a.Validate(t); err != nil {
		return nil, err
	}
	return a, nil
}

// With returns a copy of a with key set to value; a stays unchanged.
func (a Attrs) With(key, value string) Attrs {
	out := make(Attrs, len(a)+1)
	maps.Copy(out, a)
	out[key] = value
	return out
}
