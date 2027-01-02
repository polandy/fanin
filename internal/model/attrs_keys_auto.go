package model

// AttrOption is the label of the option fanin picked in an auto_answered event.
const AttrOption = "option"

// AttrLimit is the limit on self-help that left a stop to the owner, the AttrLimit of an auto_refused event.
const AttrLimit = "limit"

// SelfHelpLimit names the limit on self-help that left a stop to the owner; auto_refused carries it as AttrLimit.
type SelfHelpLimit string

// The limits.
const (
	LimitAnswersPerTask SelfHelpLimit = "answers_per_task"
	LimitResumesPerTask SelfHelpLimit = "resumes_per_task"
	LimitClass          SelfHelpLimit = "class"
	LimitSameCause      SelfHelpLimit = "same_cause"
)

// AllSelfHelpLimits lists every SelfHelpLimit.
var AllSelfHelpLimits = []SelfHelpLimit{LimitAnswersPerTask, LimitResumesPerTask, LimitClass, LimitSameCause}

var (
	autoAnsweredSpec = map[string]attrSpec{AttrClass: valueSet(AllStopClasses), AttrStopCause: valueSet(AllStopCauses),
		AttrOption: {}}
	autoRefusedSpec = map[string]attrSpec{AttrClass: valueSet(AllStopClasses), AttrRule: {}, AttrQuestion: {},
		AttrLimit: valueSet(AllSelfHelpLimits)}
)
