package wire

import "time"

// FormalProperty is one property of a project's formal coverage with its latest stored result.
type FormalProperty struct {
	Area      string `json:"area"`
	Property  string `json:"property"`
	Statement string `json:"statement"`
	Harm      string `json:"harm"`
	Tool      string `json:"tool"`
	// ToolVersion is the pinned version of the tool.
	ToolVersion string `json:"tool_version"`
	Bounds      string `json:"bounds"`
	SyncCommit  string `json:"sync_commit"`
	// Coverage lists the file globs of the code the model stands for.
	Coverage []string `json:"coverage"`
	// Functions lists the functions in those files the model stands for.
	Functions []string `json:"functions"`
	// Outcome is the area's latest outcome; empty when no run has checked the area.
	Outcome string `json:"outcome"`
	// Stale is true when the area's latest outcome is stale: its model no longer matches the code.
	Stale     bool       `json:"stale"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	RunID     string     `json:"run_id,omitempty"`
}

// FormalProject is GET /api/v1/projects/{p}/formal.
type FormalProject struct {
	Project    string           `json:"project"`
	Properties []FormalProperty `json:"properties"`
}

// FormalResult is one area's stored result of a run.
type FormalResult struct {
	Area           string   `json:"area"`
	Outcome        string   `json:"outcome"`
	Tool           string   `json:"tool"`
	ToolVersion    string   `json:"tool_version"`
	Bounds         string   `json:"bounds"`
	Counterexample []string `json:"counterexample"`
	// StateGraph is the stored graph JSON; nil when none.
	StateGraph *FormalGraph `json:"state_graph,omitempty"`
	SyncCommit string       `json:"sync_commit"`
	HeadSHA    string       `json:"head_sha"`
	CheckedAt  time.Time    `json:"checked_at"`
}

// FormalRun is GET /api/v1/runs/{id}/formal.
type FormalRun struct {
	RunID   string         `json:"run_id"`
	Results []FormalResult `json:"results"`
}

// FormalGraph is the state graph of a check: the states and the steps between them.
type FormalGraph struct {
	Nodes []FormalNode `json:"nodes"`
	Edges []FormalEdge `json:"edges"`
}

// FormalNode is one state of a FormalGraph.
type FormalNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// FormalEdge is one step between two states of a FormalGraph.
type FormalEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label"`
}
