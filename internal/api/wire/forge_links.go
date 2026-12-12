package wire

// ForgeLinks are the URL prefixes of one repository on its forge; a reference's URL is the prefix plus the PR
// number, commit SHA, branch name or CI run id (SCENARIOS UI-29).
type ForgeLinks struct {
	PR     string `json:"pr"`
	Commit string `json:"commit"`
	Branch string `json:"branch"`
	Run    string `json:"run"`
}
