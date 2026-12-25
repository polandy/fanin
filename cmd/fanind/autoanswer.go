package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/owner"
)

// takeOverAutoAnswer logs the moved keys of cfg and hands the auto_answer entries to the owner service, which takes
// them over once. An invalid value is logged and the start goes on (AU-22).
func takeOverAutoAnswer(ctx context.Context, svc *owner.Service, cfg config.Config, log *slog.Logger) error {
	movedKeyNotes{log}.Apply(cfg)
	var entries []owner.AutoAnswerEntry
	for _, p := range cfg.Projects {
		if p.AutoAnswer != nil {
			entries = append(entries, owner.AutoAnswerEntry{Project: p.Name, Value: p.AutoAnswer.Value})
		}
	}
	err := svc.TakeOverAutoAnswer(ctx, entries)
	if errors.Is(err, owner.ErrInvalidSetting) {
		log.ErrorContext(ctx, "fanind: auto_answer not taken over", "err", err)
		return nil
	}
	return err
}

// movedKeyNotes says which written keys have no effect, at the start and at each reload.
type movedKeyNotes struct{ log *slog.Logger }

// Check accepts every config: a moved key refuses nothing.
func (movedKeyNotes) Check(config.Config) error { return nil }

// Apply logs one warning per moved key.
func (n movedKeyNotes) Apply(c config.Config) {
	for _, w := range c.MovedKeys() {
		n.log.Warn("fanind: a config key has no effect", "detail", w)
	}
}
