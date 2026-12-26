package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// takeOverAutoAnswer hands the auto_answer entries of cfg to the owner service, which takes them over once, and
// logs the moved keys. An invalid value is logged and the start goes on (AU-22).
func takeOverAutoAnswer(ctx context.Context, svc *owner.Service, cfg config.Config, log *slog.Logger) error {
	var entries []owner.AutoAnswerEntry
	for _, p := range cfg.Projects {
		if p.AutoAnswer != nil {
			entries = append(entries, owner.AutoAnswerEntry{Project: p.Name, Value: p.AutoAnswer.Value})
		}
	}
	// A false under defaults also holds for projects added later.
	if d := cfg.DefaultAutoAnswer; d != nil && d.Value == false {
		entries = append(entries, owner.AutoAnswerEntry{Project: store.OwnerScopeGlobal, Value: false})
	}
	err := svc.TakeOverAutoAnswer(ctx, entries)
	if errors.Is(err, owner.ErrInvalidSetting) {
		log.ErrorContext(ctx, "fanind: auto_answer not taken over", "err", err)
		err = nil
	}
	movedKeyNotes{svc, log}.Apply(cfg)
	return err
}

// movedKeyNotes says which written keys still count or have no effect, at the start and at each reload.
type movedKeyNotes struct {
	svc *owner.Service
	log *slog.Logger
}

// Check accepts every config: a moved key refuses nothing.
func (movedKeyNotes) Check(config.Config) error { return nil }

// Apply logs one warning per moved key.
func (n movedKeyNotes) Apply(c config.Config) {
	ctx := context.Background()
	noEffect := func(p config.Project) bool {
		ok, err := n.svc.EntryHasNoEffect(ctx, p.Name, p.AutoAnswer.Value)
		if err != nil {
			n.log.ErrorContext(ctx, "fanind: read whether auto_answer is taken over", "project", p.Name, "err", err)
		}
		return ok
	}
	for _, w := range c.MovedKeys(noEffect) {
		n.log.Warn("fanind: a moved config key", "detail", w)
	}
}
