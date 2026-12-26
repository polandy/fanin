package config

// Chain is how a project runs tasks with an after task (SCENARIOS CH-118).
type Chain struct {
	// Stack lets a task start on the PR branch of its only unfinished after task while that one gates.
	Stack bool `yaml:"stack"`
}
