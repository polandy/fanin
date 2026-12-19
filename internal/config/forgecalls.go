package config

import (
	"cmp"
	"time"
)

// Defaults of forge_calls when unset; they match the forge package's defaults (SCENARIOS GH-96 to GH-99).
const (
	DefaultForgeMaxConcurrent    = 4
	DefaultForgeMinSpacing       = 250 * time.Millisecond
	DefaultForgeSecondaryRetries = 3
	DefaultForgePRViewTTL        = 10 * time.Second
)

// ForgeCalls is fanin.yaml's forge_calls: the process-wide limit on GitHub calls, the secondary-limit retries and the
// PR view cache.
type ForgeCalls struct {
	// MaxConcurrent caps the gh calls running at once; the schema requires at least 1.
	MaxConcurrent int `yaml:"max_concurrent"`
	// MinSpacing is the least time between two call starts.
	MinSpacing Duration `yaml:"min_spacing"`
	// SecondaryRetries is how often a secondary rate limit is retried before it surfaces.
	SecondaryRetries int `yaml:"secondary_retries"`
	// PRViewTTL is how long a PR view is reused.
	PRViewTTL Duration `yaml:"pr_view_ttl"`
}

// withDefaults fills the unset keys.
func (f ForgeCalls) withDefaults() ForgeCalls {
	return ForgeCalls{MaxConcurrent: cmp.Or(f.MaxConcurrent, DefaultForgeMaxConcurrent),
		MinSpacing:       cmp.Or(f.MinSpacing, Duration(DefaultForgeMinSpacing)),
		SecondaryRetries: cmp.Or(f.SecondaryRetries, DefaultForgeSecondaryRetries),
		PRViewTTL:        cmp.Or(f.PRViewTTL, Duration(DefaultForgePRViewTTL))}
}
