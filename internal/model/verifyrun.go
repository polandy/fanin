package model

import "time"

// VerifyVerdict is the outcome of a verify run.
type VerifyVerdict string

// The verdicts of a verify run.
const (
	// VerifyPass is a head that works.
	VerifyPass VerifyVerdict = "pass"
	// VerifyFail is a head that is broken, or a run that timed out.
	VerifyFail VerifyVerdict = "fail"
	// VerifySkillBroken is a skill that failed, not the head.
	VerifySkillBroken VerifyVerdict = "skill_broken"
	// VerifyFormalMaintenance is a head whose formal model is stale or wrong: no verdict on the head, the model is maintained.
	VerifyFormalMaintenance VerifyVerdict = "formal_maintenance"
)

// FeatureVerdict is the outcome of one feature in a verify run.
type FeatureVerdict string

// The verdicts of a feature.
const (
	// FeaturePass is a feature that works.
	FeaturePass FeatureVerdict = "pass"
	// FeatureFail is a feature that is broken.
	FeatureFail FeatureVerdict = "fail"
	// FeatureSkipped is a selected feature the run did not drive.
	FeatureSkipped FeatureVerdict = "skipped"
)

// Valid reports whether v is one of the three verdicts.
func (v FeatureVerdict) Valid() bool {
	return v == FeaturePass || v == FeatureFail || v == FeatureSkipped
}

// Valid reports whether v is one of the verdicts.
func (v VerifyVerdict) Valid() bool {
	return v == VerifyPass || v == VerifyFail || v == VerifySkillBroken || v == VerifyFormalMaintenance
}

// VerifyRunsMax bounds every list of verify runs.
const VerifyRunsMax = 200

// FeatureResult is one feature's verdict in a verify run; it is also the entry of verify.json's features list.
type FeatureResult struct {
	Name    string         `json:"name"`
	Verdict FeatureVerdict `json:"verdict"`
	Reasons []string       `json:"reasons"`
}

// VerifyRun is the record of one verify run of a PR head (SCENARIOS VU-4). It is a record only: the feature map
// never reads it.
type VerifyRun struct {
	ID      int64
	Project string
	TaskID  TaskID
	RunID   RunID
	PR      int
	Head    string
	BaseSHA string
	Verdict VerifyVerdict
	// Features are the per-feature results the run reported, none for a run without a list.
	Features []FeatureResult
	// EvidenceDir is where the run's evidence was written, empty for a head that needed no run.
	EvidenceDir string
	// EvidenceGone is set when a row is read and EvidenceDir no longer exists (swept, SW-4); it is never stored.
	EvidenceGone bool
	CreatedAt    time.Time
}
