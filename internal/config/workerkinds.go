package config

import (
	"time"

	"github.com/polandy/fanin/internal/model"
)

// WorkerKind is one way to run a worker; a kind without Models takes no model.
type WorkerKind struct {
	Runtime      string   `yaml:"runtime"`
	Models       []string `yaml:"models,omitempty"`
	DefaultModel string   `yaml:"default_model,omitempty"`
	OptInModels  []string `yaml:"opt_in_models,omitempty"` // only an explicit owner model selects these (MC-7)
	EffortLadder []string `yaml:"effort_ladder,omitempty"` // low to high; empty is off (AW-58)
	// ModelLadder are the kind's models, cheapest first, a task climbs after failed rounds; empty is off (MC-9).
	ModelLadder []string `yaml:"model_ladder,omitempty"`
	// CacheTTL is the prompt cache TTL the kind's runs ask for, 5m or 1h; empty is 5m (SCENARIOS SF-46).
	CacheTTL string `yaml:"cache_ttl,omitempty"`
	// Usage, when set, gates each run of the kind on its usage windows (SCENARIOS QD-1).
	Usage *Usage `yaml:"usage,omitempty"`
}

// The defaults of a usage block (SCENARIOS QD-1).
const (
	DefaultUsageWarnPct = 80
	DefaultUsageRecheck = 10 * time.Minute
)

// Usage is the usage source and window sizes of a worker kind's account (SCENARIOS QD-1 to QD-8).
type Usage struct {
	// Command prints the kind's usage reading as JSON (quota.ParseReading).
	Command []string `yaml:"command"`
	// FiveHourTokens and WeeklyTokens are the billable tokens a full window holds.
	FiveHourTokens int64 `yaml:"five_hour_tokens"`
	WeeklyTokens   int64 `yaml:"weekly_tokens"`
	// NeedTokens is a run's need while the ledger has too few runs for a median.
	NeedTokens int64 `yaml:"need_tokens"`
	// WarnPct is the window share past which the owner is warned once per window.
	WarnPct int `yaml:"warn_pct"`
	// Recheck is how long an unknown reading holds dispatch before it is read again.
	Recheck Duration `yaml:"recheck"`
}

// QuotaCandidate is one entry of a project's quota fallback list: a worker kind and, for a kind with models, a model.
type QuotaCandidate struct {
	Kind  string `yaml:"kind"`
	Model string `yaml:"model,omitempty"`
}

// CacheTTLDuration is the prompt cache TTL of the kind; Load has checked the value.
func (k WorkerKind) CacheTTLDuration() time.Duration {
	if k.CacheTTL == model.CacheTTLLongName {
		return model.CacheTTLLong
	}
	return model.CacheTTLShort
}
