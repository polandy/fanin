package sched

import (
	"context"
	"errors"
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

// PostsPerTurn bounds the posts one loop turn takes, so a stream of them never keeps the next step, a due timer or a
// drain waiting (SCENARIOS OB-46).
const PostsPerTurn = 64

// takePosts runs first, when set, and then every post that waits on the loop, in the order they came: at most
// PostsPerTurn, and none once ctx ended or a drain was asked for.
func (s *Scheduler) takePosts(ctx context.Context, first func(context.Context)) {
	if ctx.Err() != nil {
		return
	}
	taken := 0
	if first != nil {
		s.runPost(ctx, first)
		taken++
	}
	for ; taken < PostsPerTurn && ctx.Err() == nil && !s.drainAsked(); taken++ {
		select {
		case fn := <-s.done:
			s.runPost(ctx, fn)
		default:
			return
		}
	}
}

// runPost runs one post and beats the watchdog: a turn of many slow posts is no hung loop (SCENARIOS WD-12).
func (s *Scheduler) runPost(ctx context.Context, fn func(context.Context)) {
	s.timed(ctx, phasePosted, func() { fn(ctx) })
	s.d.Beat()
}

// drainAsked reports whether a drain or a stop was asked for that the loop has not begun yet.
func (s *Scheduler) drainAsked() bool {
	select {
	case <-s.drainStart:
		return true
	case <-s.drainStop:
		return true
	default:
		return false
	}
}

// goCounted runs fn on its own goroutine through safego.Go and counts it in background until fn returns.
func (s *Scheduler) goCounted(ctx context.Context, log *slog.Logger, fn func(context.Context)) {
	s.background.Add(1)
	safego.Go(ctx, log, func(ctx context.Context) {
		defer s.endBackground()
		fn(context.WithValue(ctx, offLoopKey{}, true))
	})
}

// ErrOffLoop is a loop-only call made on a background goroutine (SCENARIOS MG-53).
var ErrOffLoop = errors.New("sched: loop-only call made off the loop")

// offLoopKey marks the context of a goroutine goCounted started.
type offLoopKey struct{}

// isOffLoop reports whether ctx belongs to a goroutine goCounted started.
func isOffLoop(ctx context.Context) bool {
	off, _ := ctx.Value(offLoopKey{}).(bool)
	return off
}

// endBackground takes one goroutine or post off background, then tells backgroundEnded.
func (s *Scheduler) endBackground() {
	s.background.Add(-1)
	if s.backgroundEnded != nil {
		s.backgroundEnded()
	}
}
