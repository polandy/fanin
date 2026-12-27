package config

import "time"

// DefaultDrainTimeout is drain_timeout when unset: the 30m default review plus margin (SCENARIOS RP-19).
const DefaultDrainTimeout = 40 * time.Minute

// StopTimeout mirrors TimeoutStopSec of deploy/systemd/fanind.service; drain_timeout must stay below it.
const StopTimeout = 45 * time.Minute

// DefaultSelfDeployRetry is self_deploy.retry_after when unset (SCENARIOS DP-12).
const DefaultSelfDeployRetry = 20 * time.Minute

// SelfDeploy is fanin.yaml's self_deploy: the project whose merges fanind deploys onto itself and how.
type SelfDeploy struct {
	Project string `yaml:"project"`
	// Command runs as sh -c in the state directory; it must detach the deploy, e.g. through systemd-run.
	Command string `yaml:"command"`
	// RetryAfter is how long fanind waits after a failed deploy before it triggers again.
	RetryAfter Duration `yaml:"retry_after"`
	// MinInterval is the least time between the last deploy and the next trigger; zero is off.
	MinInterval Duration `yaml:"min_interval"`
}
