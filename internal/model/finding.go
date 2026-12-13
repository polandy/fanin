package model

// Layer is the rung of the quality ladder a finding belongs on (SCENARIOS QL-12).
type Layer string

// The layers, from the lowest rung up.
const (
	LayerCompiler Layer = "compiler"
	LayerCheck    Layer = "check"
	LayerVerify   Layer = "verify"
	LayerReview   Layer = "review"
	LayerHuman    Layer = "human"
)

// AllLayers lists every Layer.
var AllLayers = []Layer{LayerCompiler, LayerCheck, LayerVerify, LayerReview, LayerHuman}

// Severity is how much a finding weighs.
type Severity string

// The severities.
const (
	SeverityBlocker Severity = "blocker"
	SeverityMajor   Severity = "major"
	SeverityMinor   Severity = "minor"
)

// AllSeverities lists every Severity.
var AllSeverities = []Severity{SeverityBlocker, SeverityMajor, SeverityMinor}

// Finding is one remark of a review. Rule is a catalogue id or a new key; its JSON form is the detail of an
// EventReviewFinding.
type Finding struct {
	Rule     string   `json:"rule"`
	Layer    Layer    `json:"layer"`
	Path     string   `json:"path"`
	Severity Severity `json:"severity"`
	// Lesson is an optional one-line rule a later worker should follow (SCENARIOS QL-31).
	Lesson string `json:"lesson,omitempty"`
}
