// Package reload swaps fanind's config at runtime: load and validate the directory again, hand the result to the
// scheduler and every consumer, record it (spec: docs/dev/spec/config.md, Runtime reload; SCENARIOS CR-1 to CR-10).
package reload

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The reload sentinels.
var (
	// ErrConfig is a new config the validator refused; the old one stays (SCENARIOS CR-2, CR-3).
	ErrConfig = errors.New("reload: config refused")
	// ErrRefused is a valid config the scheduler or a consumer cannot take now; the old one stays (CR-5, CR-10).
	ErrRefused = errors.New("reload: refused")
	// ErrUnrecorded is an applied reload whose event the store did not take.
	ErrUnrecorded = errors.New("reload: applied but not recorded")
)

// Reconfigurer takes a new config whole or refuses it; the scheduler is one.
type Reconfigurer interface {
	Reconfigure(ctx context.Context, cfg config.Config) error
}

// Hook is a consumer that checks the new config before anyone takes it and applies it after everyone did.
type Hook interface {
	Check(next config.Config) error
	Apply(next config.Config)
}

// Service runs the reloads of one fanind, one at a time.
type Service struct {
	// Dir is the config directory to load again.
	Dir string
	// Live is the config fanind runs with; a reload swaps it.
	Live *config.Live
	// Store records the config_reloaded event.
	Store *store.Store
	// Sched takes the new config first; nil means fanind runs without a scheduler (CR-10).
	Sched Reconfigurer
	// Hooks are checked before and applied after the scheduler, in order.
	Hooks []Hook
	// Applied, if set, runs after the new config is live; its error is logged and never undoes the reload.
	Applied func(ctx context.Context, next config.Config) error
	// Log records each reload and its outcome.
	Log *slog.Logger
	mu  sync.Mutex
}

// Result lists what a reload changed: Applied are the live and next-run keys, Kept the restart-only keys that
// stay at their old value until the next start (SCENARIOS CR-1, CR-4).
type Result struct {
	Applied []config.Change
	Kept    []config.Change
}

const detailNoChange = "no changes"

// Detail is the one-line summary of the reload, the detail of its event and the answer of the command.
func (r Result) Detail() string {
	byClass := map[config.Class][]string{}
	for _, c := range r.Applied {
		byClass[c.Class] = append(byClass[c.Class], c.Key)
	}
	var parts []string
	for _, class := range []config.Class{config.ClassLive, config.ClassNextRun} {
		if keys := byClass[class]; len(keys) > 0 {
			parts = append(parts, string(class)+": "+strings.Join(keys, ", "))
		}
	}
	if len(r.Kept) > 0 {
		keys := make([]string, 0, len(r.Kept))
		for _, c := range r.Kept {
			keys = append(keys, c.Key)
		}
		parts = append(parts, "kept until restart: "+strings.Join(keys, ", "))
	}
	if len(parts) == 0 {
		return detailNoChange
	}
	return strings.Join(parts, "; ")
}

// Reload loads Dir again and applies it: a config the validator, the scheduler or a hook refuses leaves everything
// as it was; restart-only keys keep their old values and are reported as kept (SCENARIOS CR-1 to CR-5, CR-10).
func (s *Service) Reload(ctx context.Context) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.Live.Current()
	loaded, err := config.Load(s.Dir)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w; the running config stays", ErrConfig, err)
	}
	var res Result
	for _, c := range config.Diff(old, loaded) {
		if c.Class == config.ClassRestart {
			res.Kept = append(res.Kept, c)
		} else {
			res.Applied = append(res.Applied, c)
		}
	}
	next := config.KeepRestartOnly(loaded, old)
	if s.Sched == nil {
		for _, p := range next.Projects {
			if p.Loop == config.LoopFanin {
				return Result{}, fmt.Errorf("%w: project %s has loop: %s but fanind started without a scheduler; "+
					"restart fanind to drive it", ErrRefused, p.Name, config.LoopFanin)
			}
		}
	}
	for _, h := range s.Hooks {
		if err := h.Check(next); err != nil {
			return Result{}, fmt.Errorf("%w: %w", ErrRefused, err)
		}
	}
	if s.Sched != nil {
		if err := s.Sched.Reconfigure(ctx, next); err != nil {
			return Result{}, fmt.Errorf("%w: %w", ErrRefused, err)
		}
	}
	s.Live.Set(next)
	for _, h := range s.Hooks {
		h.Apply(next)
	}
	if s.Applied != nil {
		if err := s.Applied(ctx, next); err != nil {
			s.Log.WarnContext(ctx, "config reloaded, but a follow-up of the new config failed", "err", err)
		}
	}
	if err := s.markChange(ctx, res.Applied); err != nil {
		s.Log.WarnContext(ctx, "config reloaded, but its stats marker failed", "err", err)
	}
	detail := res.Detail()
	s.Log.InfoContext(ctx, "config reloaded", "detail", detail)
	err = s.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventConfigReloaded, Detail: detail})
		return err
	})
	if err != nil {
		return res, fmt.Errorf("%w: %w", ErrUnrecorded, err)
	}
	return res, nil
}

// notBehaviour are the keys that only shape what stats and metrics show or cost; changing them is no change to compare.
var notBehaviour = []string{"stats", "metrics", "prices", "subscription", "telemetry_retention", "event_retention", "archive_after"}

// behaviourKey reports whether a changed key steers what fanin does (SCENARIOS SF-41).
func behaviourKey(key string) bool {
	if strings.HasSuffix(key, ".color") {
		return false
	}
	for _, k := range notBehaviour {
		if key == k {
			return false
		}
	}
	return true
}

// markChange records one config marker naming the applied keys that steer behaviour; none makes no marker.
func (s *Service) markChange(ctx context.Context, applied []config.Change) error {
	var keys []string
	for _, c := range applied {
		if behaviourKey(c.Key) {
			keys = append(keys, c.Key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	label := markerLabel + strings.Join(keys, ", ")
	if len(label) > model.MaxMarkerLabel {
		label = label[:model.MaxMarkerLabel-len(markerEllipsis)] + markerEllipsis
	}
	_, err := s.Store.AddStatsMarker(ctx, model.Marker{Kind: model.MarkerConfig, Label: label})
	return err
}

// The pieces of a config marker's label.
const (
	markerLabel    = "config: "
	markerEllipsis = "..."
)
