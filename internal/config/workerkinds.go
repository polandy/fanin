package config

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// WorkerKind is one way to run a worker; a kind without Models takes no model.
type WorkerKind struct {
	Runtime      string   `yaml:"runtime"`
	Models       []string `yaml:"models,omitempty"` // of an endpoint kind: the aliases of endpoint.models
	DefaultModel string   `yaml:"default_model,omitempty"`
	OptInModels  []string `yaml:"opt_in_models,omitempty"` // only an explicit owner model selects these (MC-7)
	EffortLadder []string `yaml:"effort_ladder,omitempty"` // low to high; empty is off (AW-58)
	// CacheTTL is the prompt cache TTL the kind's runs ask for, 5m or 1h; empty is 5m (SCENARIOS SF-46).
	CacheTTL string `yaml:"cache_ttl,omitempty"`
	// Usage, when set, gates each run of the kind on its usage windows (SCENARIOS QD-1).
	Usage *Usage `yaml:"usage,omitempty"`
	// Endpoint, when set, is the server the kind's runs talk to; nothing launches with it yet (SCENARIOS MC-9).
	Endpoint *Endpoint `yaml:"endpoint,omitempty"`
	// PermissionMode is the --permission-mode of the kind's runs; empty is Permission's default (SCENARIOS PM-16).
	PermissionMode model.PermissionMode `yaml:"permission_mode,omitempty"`
	// Weak makes intake check a task of the kind strictly; unset is true for an endpoint kind (SCENARIOS MC-19).
	Weak *bool `yaml:"weak,omitempty"`
}

// Permission is the kind's permission mode: the one set, else dontAsk for an endpoint kind and auto for any other.
func (k WorkerKind) Permission() model.PermissionMode {
	switch {
	case k.PermissionMode != "":
		return k.PermissionMode
	case k.Endpoint != nil:
		return model.PermissionDontAsk
	}
	return model.PermissionAuto
}

// IsWeak reports whether intake checks a task of the kind strictly.
func (k WorkerKind) IsWeak() bool {
	if k.Weak != nil {
		return *k.Weak
	}
	return k.Endpoint != nil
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

// addWorkerKinds applies the defaults of each kind read from path and checks its endpoint.
func addWorkerKinds(into map[string]WorkerKind, path string, kinds map[string]WorkerKind) error {
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		k := kinds[name]
		if u := k.Usage; u != nil {
			u.WarnPct, u.Recheck = cmp.Or(u.WarnPct, DefaultUsageWarnPct), cmp.Or(u.Recheck, Duration(DefaultUsageRecheck))
		}
		if err := checkEndpoint(path, name, k); err != nil {
			return err
		}
		if err := checkPermissionMode(path, name, k); err != nil {
			return err
		}
		if k.Endpoint != nil {
			k.Models = slices.Sorted(maps.Keys(k.Endpoint.Models))
		}
		into[name] = k
	}
	return nil
}

// CacheTTLDuration is the prompt cache TTL of the kind; Load has checked the value.
func (k WorkerKind) CacheTTLDuration() time.Duration {
	if k.CacheTTL == model.CacheTTLLongName {
		return model.CacheTTLLong
	}
	return model.CacheTTLShort
}
