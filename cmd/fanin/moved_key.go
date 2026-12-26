package main

import (
	"context"
	"log/slog"
	"os"
	"slices"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// movedKeys reads the store of cfg to say which moved keys can be deleted. A store that does not open or read, as
// before the first start, proves no take-over, so the entry counts (AU-22).
func movedKeys(ctx context.Context, cfg config.Config) (noEffect func(config.Project) bool, closeStore func() error) {
	counts, nothing := func(config.Project) bool { return false }, func() error { return nil }
	if !slices.ContainsFunc(cfg.Projects, func(p config.Project) bool { return p.AutoAnswer != nil }) {
		return counts, nothing
	}
	// A read-only open of a missing file must not be tried: it says nothing a stat does not.
	if _, err := os.Stat(cfg.Store); err != nil {
		return counts, nothing
	}
	st, err := store.Open(ctx, cfg.Store, clock.Real{}, store.ReadOnly())
	if err != nil {
		return counts, nothing
	}
	svc := owner.New(st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
	return func(p config.Project) bool {
		ok, err := svc.EntryHasNoEffect(ctx, p.Name, p.AutoAnswer.Value)
		return err == nil && ok
	}, st.Close
}
