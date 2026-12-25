package sched

import (
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/safego"
)

// post hands fn to the loop goroutine and reports whether it took fn; it gives up when ctx ends first.
func (s *Scheduler) post(ctx context.Context, fn func(context.Context)) bool {
	return s.postWithin(ctx, nil, fn) == postTaken
}

// The outcomes of postWithin.
const (
	postTaken = iota
	postCancelled
	postExpired
)

// postWithin is post that also gives up when expire fires first; a nil expire never does.
func (s *Scheduler) postWithin(ctx context.Context, expire <-chan time.Time, fn func(context.Context)) int {
	s.background.Add(1)
	select {
	case s.done <- func(ctx context.Context) {
		defer s.endBackground()
		fn(ctx)
	}:
		return postTaken
	case <-ctx.Done():
		s.endBackground()
		return postCancelled
	case <-expire:
		s.endBackground()
		return postExpired
	}
}

// goCounted runs fn on its own goroutine through safego.Go and counts it in background until fn returns.
func (s *Scheduler) goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context)) {
	s.background.Add(1)
	safego.Go(ctx, log, func(ctx context.Context) {
		defer s.endBackground()
		fn(ctx)
	})
}

// endBackground takes one goroutine or post off background, then tells backgroundEnded.
func (s *Scheduler) endBackground() {
	s.background.Add(-1)
	if s.backgroundEnded != nil {
		s.backgroundEnded()
	}
}
