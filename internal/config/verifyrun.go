package config

// VerifyRun is a project's verify_run block with the schema defaults applied.
type VerifyRun struct {
	// Skill is the directory under .claude/skills/ on the base branch the verify agent runs.
	Skill string `yaml:"skill"`
	// RequiredFor are the globs a PR's changed files must match for a verify run to be required.
	RequiredFor []string `yaml:"required_for"`
	// Host is the host the run starts on; always local (SCENARIOS VF-3).
	Host    string   `yaml:"host"`
	Timeout Duration `yaml:"timeout"`
	// Model is the verify agent's model; empty means the worker's.
	Model string `yaml:"model,omitempty"`
}
