package config

import "time"

// DefaultDrainTimeout is drain_timeout when unset: the 30m default review plus margin (SCENARIOS RP-19).
const DefaultDrainTimeout = 40 * time.Minute

// StopTimeout mirrors TimeoutStopSec of deploy/systemd/fanind.service; drain_timeout must stay below it.
const StopTimeout = 45 * time.Minute

// DefaultSelfDeployRetry is self_deploy.retry_after when unset (SCENARIOS DP-12).
const DefaultSelfDeployRetry = 20 * time.Minute

// DefaultVerifyHoldMax is self_deploy.verify_hold_max when unset, also without self_deploy (SCENARIOS RP-59).
const DefaultVerifyHoldMax = 5 * time.Minute

// SelfDeploy is fanin.yaml's self_deploy: the project whose merges fanind deploys onto itself and how.
type SelfDeploy struct {
	Project string `yaml:"project"`
	// Command runs as sh -c in the state directory; it must detach the deploy, e.g. through systemd-run.
	Command string `yaml:"command"`
	// RetryAfter is how long fanind waits after a failed deploy before it triggers again.
	RetryAfter Duration `yaml:"retry_after"`
	// MinInterval is the least time between the last deploy and the next trigger; zero is off.
	MinInterval Duration `yaml:"min_interval"`
	// VerifyHoldMax is the file's self_deploy.verify_hold_max. It is read into Config.VerifyHold, which a reload applies
	// at once, and is zero in a built Config.
	VerifyHoldMax Duration `yaml:"verify_hold_max"`
}

// VerifyHoldMax is how long a drain may hold new verify runs before it asks the hosts to end the steps that run
// (SCENARIOS RP-59). Unlike the rest of self_deploy it is live: a reload applies it (KeyVerifyHoldMax).
func (c Config) VerifyHoldMax() time.Duration {
	if c.VerifyHold > 0 {
		return c.VerifyHold.Std()
	}
	return DefaultVerifyHoldMax
}

// KeyVerifyHoldMax is the reload's key for self_deploy.verify_hold_max, the one live key of the restart-only
// self_deploy block (SCENARIOS RP-59, CR-4).
const KeyVerifyHoldMax = "self_deploy.verify_hold_max"
