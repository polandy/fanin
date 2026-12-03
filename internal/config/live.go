package config

import "sync/atomic"

// Source answers the config as it is now; a Config value is a fixed Source, a *Live follows reloads (CR-1).
type Source interface {
	Current() Config
}

// Current returns c itself: a Config value never changes.
func (c Config) Current() Config { return c }

// Live holds the config the daemon runs with and swaps it whole on a reload (SCENARIOS CR-1).
type Live struct {
	cfg atomic.Pointer[Config]
}

// NewLive holds cfg until the first Set.
func NewLive(cfg Config) *Live {
	l := &Live{}
	l.cfg.Store(&cfg)
	return l
}

// Current returns the config of the last Set; readers never see a half-swapped config.
func (l *Live) Current() Config { return *l.cfg.Load() }

// Set replaces the config at once.
func (l *Live) Set(cfg Config) { l.cfg.Store(&cfg) }
