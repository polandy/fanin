package wire

// ForgeLinks are the URL prefixes of one repository on its forge; a reference's URL is the prefix plus the PR
// number, commit SHA, branch name or CI run id (SCENARIOS UI-29).
type ForgeLinks struct {
	PR     string `json:"pr"`
	Commit string `json:"commit"`
	Branch string `json:"branch"`
	Run    string `json:"run"`
}

// FixOrigin is the merge that turned a base branch red, as its fix task records it (SCENARIOS UI-30).
type FixOrigin struct {
	// PR is the merged PR; 0 when the red head's headline names none.
	PR int `json:"pr,omitempty"`
	// PRURL links PR on its forge; empty without a forge URL or a PR.
	PRURL string `json:"pr_url,omitempty"`
	// Head is the commit that went red.
	Head string `json:"head,omitempty"`
	// Detail is the sentence the task shows, such as "fixes red main after #41".
	Detail string `json:"detail"`
}
