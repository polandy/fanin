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
