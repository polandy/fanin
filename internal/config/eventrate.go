package config

import "time"

// Defaults of event_rate when unset (SCENARIOS OB-25).
const (
	DefaultEventRateMax    = 1000
	DefaultEventRateWindow = 10 * time.Minute
)

// EventRate is fanin.yaml's event_rate: one event type with more than MaxPerType events inside Window raises an
// owner notice.
type EventRate struct {
	MaxPerType int      `yaml:"max_per_type"`
	Window     Duration `yaml:"window"`
}
