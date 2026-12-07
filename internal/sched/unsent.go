package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
)

// UnsentSubmitted is the log message of fanin text found unsent in a worker's input box and submitted with Enter.
const UnsentSubmitted = "sched: unsent message submitted"

// promptSubmitted sends text through rt; text the runtime reports still in the input box gets one more Enter,
// never a second send (AW-45).
func promptSubmitted(ctx context.Context, rt runtime.WorkerRuntime, log *slog.Logger, h runtime.RunHandle,
	text string) error {
	err := rt.Prompt(ctx, h, text)
	if !errors.Is(err, runtime.ErrNotSubmitted) {
		return err
	}
	if perr := rt.Press(ctx, h, runtime.KeyEnter); perr != nil {
		return fmt.Errorf("%w; the retried Enter failed too: %w", err, perr)
	}
	log.InfoContext(ctx, UnsentSubmitted, "agent", h.Agent, "pane", h.Pane, "cause", err)
	return nil
}

// submitUnsent presses Enter on a worker whose tail shows fanin text left in the input box, once until the worker
// works again, and keeps the run; it reports whether it took ev. A failed Enter runs next, today's handling (AW-44,
// AW-48).
func (s *Scheduler) submitUnsent(ctx context.Context, p config.Project, w *watch, ev runtime.RunEvent,
	next func(ctx context.Context) error) bool {
	if w.submitted || !unsentIn(ev) {
		return false
	}
	w.submitted = true
	log := s.logFor(p.Name, w.run.TaskID, w.run.ID)
	h := handle(p.Name, w.run)
	s.goCounted(ctx, log, func(ctx context.Context) {
		err := s.d.Runtime.Press(ctx, h, runtime.KeyEnter)
		s.post(ctx, func(ctx context.Context) {
			if err == nil {
				log.InfoContext(ctx, UnsentSubmitted, "agent", h.Agent, "pane", h.Pane)
				return
			}
			log.WarnContext(ctx, "sched: Enter on unsent input failed", "agent", h.Agent, "err", err)
			if s.watched[h.RunID] != w || ctx.Err() != nil {
				return
			}
			if err := next(ctx); err != nil {
				s.fail(ctx, err)
			}
		})
	})
	return true
}

// unsentIn reports fanin text left in the input box: the runtime saw its own text there, or the tail shows a paste.
func unsentIn(ev runtime.RunEvent) bool { return ev.Unsent || screen.Unsent(ev.Tail, "") }
