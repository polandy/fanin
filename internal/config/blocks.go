package config

// Permissions are a project's rules for the permission prompts of its workers.
type Permissions struct {
	// Allow are the Claude Code permission rules fanind approves; every other prompt goes to the owner.
	Allow []string `yaml:"allow"`
}

// FormalVerify is a project's formal_verify block with the schema defaults applied.
type FormalVerify struct {
	// Timeout kills a formal verification run that is still going; the kill is no verdict (SCENARIOS FV-1).
	Timeout Duration `yaml:"timeout"`
}

// Milestones is a project's milestones block.
type Milestones struct {
	// Acceptance is the instructions of each milestone's acceptance task (SCENARIOS MS-5).
	Acceptance string `yaml:"acceptance"`
	// Release is the instructions of the release task after an approved acceptance; empty means no release (MS-8).
	Release string `yaml:"release,omitempty"`
}
