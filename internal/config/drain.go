package config

import "time"

// DefaultDrainTimeout is drain_timeout when unset: the 30m default review plus margin (SCENARIOS RP-19).
const DefaultDrainTimeout = 40 * time.Minute

// StopTimeout mirrors TimeoutStopSec of deploy/systemd/fanind.service; drain_timeout must stay below it.
const StopTimeout = 45 * time.Minute
