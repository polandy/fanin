package wire

import "time"

// The states of a task's verify view.
const (
	// VerifyStateNeverVerified is a task no verify run has recorded.
	VerifyStateNeverVerified = "never_verified"
	// VerifyStateVerified is a task with at least one recorded verify run; the view shows the newest.
	VerifyStateVerified = "verified"
)

// The modes of a verified head, as featuremap.Select decides them.
const (
	// VerifyModeRun is a head whose selected features were driven.
	VerifyModeRun = "run"
	// VerifyModeDocsOnly is a docs-only head: no run, status success.
	VerifyModeDocsOnly = "docs_only"
	// VerifyModeBootstrap is a head that only touches the verify skill: no run, status success.
	VerifyModeBootstrap = "bootstrap"
)

// The sources of the feature map a task's view used.
const (
	// VerifyMapHead is the map of the PR head: the diff changed a feature file.
	VerifyMapHead = "head"
	// VerifyMapBase is the map of the base branch as the run fetched it.
	VerifyMapBase = "base"
)

// VerifyNotConfigured is the message of every verify view of a project without a verify_run block.
const VerifyNotConfigured = "not configured: the project has no verify_run block; add one to its project file"

// VerifyResult is the newest driven result of a feature (pass or fail; a skipped feature was not driven).
type VerifyResult struct {
	Verdict string    `json:"verdict"`
	Head    string    `json:"head"`
	Run     string    `json:"run"`
	At      time.Time `json:"at"`
}

// VerifyFeature is one feature of the map with its newest result; Last is nil for a feature never verified.
type VerifyFeature struct {
	Name        string        `json:"name"`
	File        string        `json:"file"`
	Paths       []string      `json:"paths"`
	SubFeatures []string      `json:"sub_features"`
	UserPath    string        `json:"user_path"`
	Gotchas     []string      `json:"gotchas"`
	Last        *VerifyResult `json:"last"`
}

// VerifyGaps are the coverage gaps of a project's feature map.
type VerifyGaps struct {
	// NeverVerified names the features without a driven result in the project's recorded runs.
	NeverVerified []string `json:"never_verified"`
	// Unmapped lists the code files of the base branch that no feature covers, at most VerifyUnmappedShown.
	Unmapped      []string `json:"unmapped"`
	UnmappedTotal int      `json:"unmapped_total"`
}

// VerifyUnmappedShown caps VerifyGaps.Unmapped.
const VerifyUnmappedShown = 200

// VerifyRunInfo is a project's newest verify run.
type VerifyRunInfo struct {
	Run     string    `json:"run"`
	Task    string    `json:"task"`
	PR      int       `json:"pr"`
	Head    string    `json:"head"`
	Verdict string    `json:"verdict"`
	At      time.Time `json:"at"`
}

// VerifyProject is GET /api/v1/projects/{p}/verify. A project without verify_run answers Configured false and
// Message, nothing else.
type VerifyProject struct {
	Project    string `json:"project"`
	Configured bool   `json:"configured"`
	Message    string `json:"message,omitempty"`
	Skill      string `json:"skill,omitempty"`
	Base       string `json:"base,omitempty"`
	// BaseSHA is the base branch commit the map and the coverage were read at.
	BaseSHA  string          `json:"base_sha,omitempty"`
	Features []VerifyFeature `json:"features,omitempty"`
	Gaps     *VerifyGaps     `json:"gaps,omitempty"`
	LastRun  *VerifyRunInfo  `json:"last_run,omitempty"`
}

// VerifyFeatureResult is one driven feature of a run.
type VerifyFeatureResult struct {
	Name    string   `json:"name"`
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
}

// VerifyEvidence is the evidence of a run: its manifest entries, or Swept when the directory is gone.
type VerifyEvidence struct {
	Swept bool           `json:"swept"`
	Files []EvidenceFile `json:"files"`
	// Error says why the manifest is unreadable; empty when it was read or the run has no evidence.
	Error string `json:"error,omitempty"`
}

// VerifyTask is GET /api/v1/tasks/{id}/verify, for the task's newest verify run.
type VerifyTask struct {
	TaskID     string `json:"task_id"`
	Project    string `json:"project"`
	Configured bool   `json:"configured"`
	Message    string `json:"message,omitempty"`
	State      string `json:"state,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Run        string `json:"run,omitempty"`
	PR         int    `json:"pr,omitempty"`
	Head       string `json:"head,omitempty"`
	BaseSHA    string `json:"base_sha,omitempty"`
	// MapSource is where the feature map came from: the head when the diff changed a feature file, else the base.
	MapSource string    `json:"map_source,omitempty"`
	At        time.Time `json:"at,omitzero"`
	Verdict   string    `json:"verdict,omitempty"`
	Reasons   []string  `json:"reasons"`
	// Touched are the features the diff's files map to; Driven are the results the run reported.
	Touched  []string              `json:"touched"`
	Driven   []VerifyFeatureResult `json:"driven"`
	Evidence VerifyEvidence        `json:"evidence"`
}

// VerifyHistoryRun is one run in a feature's history.
type VerifyHistoryRun struct {
	Run     string    `json:"run"`
	Task    string    `json:"task"`
	Head    string    `json:"head"`
	Verdict string    `json:"verdict"`
	Reasons []string  `json:"reasons"`
	At      time.Time `json:"at"`
	// Regression is set on a fail whose next older driven result is a pass.
	Regression bool `json:"regression"`
}

// VerifyHistory is GET /api/v1/projects/{p}/verify/features/{name}/history, newest run first; Regression is the
// flag of the newest driven run.
type VerifyHistory struct {
	Project    string             `json:"project"`
	Feature    string             `json:"feature"`
	Configured bool               `json:"configured"`
	Message    string             `json:"message,omitempty"`
	Regression bool               `json:"regression"`
	Runs       []VerifyHistoryRun `json:"runs"`
}

// BoardVerify is a project's small verify summary on the board; the detail is the verify routes.
type BoardVerify struct {
	// Failing counts the features whose newest driven result in the recent runs is a fail.
	Failing int `json:"failing"`
	// Last is the project's newest run; nil before the first.
	Last *VerifyRunInfo `json:"last,omitempty"`
}
