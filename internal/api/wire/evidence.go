package wire

// EvidenceFile is one file of a verify run's manifest. URL is the owner-only route that serves it.
type EvidenceFile struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Feature     string `json:"feature"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"content_type"`
	URL         string `json:"url"`
}

// EvidenceRun is the evidence of one verify run for one PR head.
type EvidenceRun struct {
	Run    string `json:"run"`
	Number int    `json:"number"`
	// Attempt is the verify attempt of the run, runs/<run>/evidence/<attempt>/; 0 is evidence from before attempts.
	Attempt int `json:"attempt,omitempty"`
	// Head is the PR head the run verified.
	Head    string   `json:"head"`
	Verdict string   `json:"verdict"`
	Reasons []string `json:"reasons"`
	// Stale is set when the task's current head is known and differs from Head.
	Stale bool           `json:"stale"`
	Files []EvidenceFile `json:"files"`
	// Error says why the run's evidence is unreadable; empty when it was read.
	Error string `json:"error,omitempty"`
}

// EvidenceList is the evidence of a task's verify runs, newest run first (SCENARIOS VF-37).
type EvidenceList struct {
	TaskID string `json:"task_id"`
	// CurrentHead is the head of the task's latest gate verdict; empty when none is known.
	CurrentHead string        `json:"current_head,omitempty"`
	Runs        []EvidenceRun `json:"runs"`
}
