package review_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var errForgeNet = fmt.Errorf("%w: gh api: exit 1: i/o timeout", forge.ErrNetwork)

// flakyComments is a fakeForge whose Comments calls fail with errs in turn; a nil entry answers.
type flakyComments struct {
	*fakeForge
	errs  []error
	calls int
}

func (f *flakyComments) Comments(ctx context.Context, r string, n int) ([]forge.Comment, error) {
	i := f.calls
	f.calls++
	if i < len(f.errs) && f.errs[i] != nil {
		return nil, f.errs[i]
	}
	return f.fakeForge.Comments(ctx, r, n)
}

// instantClock records the waits asked for and ends each at once.
type instantClock struct {
	clock.Clock
	waits []time.Duration
}

func (c *instantClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	ch := make(chan time.Time, 1)
	ch <- c.Now()
	return ch
}

func commentsForge(errs ...error) *flakyComments {
	return &flakyComments{errs: errs, fakeForge: newForge([]forge.Comment{comment(1, "lgtm")},
		[]forge.Comment{comment(1, "lgtm"), comment(9, readyBody)})}
}

func reviewWith(t *testing.T, f *flakyComments, opts ...review.Option) (*testutil.RecordingRunner, error) {
	t.Helper()
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	s := newSetup(rr, f.fakeForge)
	logger := slog.New(slog.DiscardHandler)
	r := review.New(headless.New(runtime.Timed(rr, s.clock, logger)), &instructionGit{Runner: rr}, f, s.events, s.cfg, opts...)
	_, err := r.Review(context.Background(), request())
	return rr, err
}

func claudeRuns(rr *testutil.RecordingRunner) int {
	n := 0
	for _, c := range rr.Calls() {
		if c.Argv[0] != gitBin {
			n++
		}
	}
	return n
}

// see SCENARIOS GH-112
func TestCommentsAfterGH112(t *testing.T) {
	t.Run("GH-112_the_comments_read_keeps_ErrNetwork", func(t *testing.T) {
		for name, errs := range map[string][]error{"before": {errForgeNet}, "after": {nil, errForgeNet}} {
			t.Run(name, func(t *testing.T) {
				rr := testutil.NewRecordingRunner(t)
				scriptOK(rr, testutil.Reply{Stdout: okJSON})
				f := commentsForge(errs...)
				s := newSetup(rr, f.fakeForge)
				logger := slog.New(slog.DiscardHandler)
				r := review.New(headless.New(runtime.Timed(rr, s.clock, logger)), &instructionGit{Runner: rr}, f, s.events, s.cfg)
				_, err := r.Review(context.Background(), request())
				if !errors.Is(err, forge.ErrNetwork) {
					t.Errorf("Review = %v, want it to match forge.ErrNetwork", err)
				}
				if f.calls != len(errs) {
					t.Errorf("comments reads = %d, want %d: one read without a clock", f.calls, len(errs))
				}
			})
		}
	})

	t.Run("GH-112_a_late_read_saves_the_finished_review", func(t *testing.T) {
		c := &instantClock{Clock: clock.NewManual(start)}
		f := commentsForge(nil, errForgeNet, errForgeNet)
		rr, err := reviewWith(t, f, review.WithClock(c))
		if err != nil {
			t.Fatalf("Review: %v", err)
		}
		if got := claudeRuns(rr); got != 1 {
			t.Errorf("headless runs = %d, want 1", got)
		}
		if want := []time.Duration{10 * time.Second, 30 * time.Second}; !slices.Equal(c.waits, want) {
			t.Errorf("waits = %v, want %v", c.waits, want)
		}
	})

	t.Run("GH-112_three_delays_spent_return_the_error", func(t *testing.T) {
		c := &instantClock{Clock: clock.NewManual(start)}
		f := commentsForge(nil, errForgeNet, errForgeNet, errForgeNet, errForgeNet)
		rr, err := reviewWith(t, f, review.WithClock(c))
		if !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("Review = %v, want forge.ErrNetwork", err)
		}
		if want := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second}; !slices.Equal(c.waits, want) {
			t.Errorf("waits = %v, want %v", c.waits, want)
		}
		if got := claudeRuns(rr); got != 1 {
			t.Errorf("headless runs = %d, want 1", got)
		}
	})

	t.Run("GH-112_a_permanent_error_is_not_read_again", func(t *testing.T) {
		c := &instantClock{Clock: clock.NewManual(start)}
		f := commentsForge(nil, fmt.Errorf("%w: HTTP 401", forge.ErrAuth))
		_, err := reviewWith(t, f, review.WithClock(c))
		if !errors.Is(err, forge.ErrAuth) {
			t.Errorf("Review = %v, want forge.ErrAuth", err)
		}
		if f.calls != 2 || len(c.waits) != 0 {
			t.Errorf("reads = %d, waits = %v, want 2 reads and no wait", f.calls, c.waits)
		}
	})

	t.Run("GH-112_a_cancelled_wait_ends_the_read", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := commentsForge(nil, errForgeNet, errForgeNet)
		s := newSetup(rr, f.fakeForge)
		logger := slog.New(slog.DiscardHandler)
		r := review.New(headless.New(runtime.Timed(rr, s.clock, logger)), &instructionGit{Runner: rr}, f, s.events, s.cfg,
			review.WithClock(cancelClock{Clock: s.clock, cancel: cancel}))
		_, err := r.Review(ctx, request())
		if !errors.Is(err, context.Canceled) || !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("Review = %v, want context.Canceled and forge.ErrNetwork", err)
		}
	})
}

// cancelClock cancels the caller instead of ending the wait.
type cancelClock struct {
	clock.Clock
	cancel context.CancelFunc
}

func (c cancelClock) After(time.Duration) <-chan time.Time {
	c.cancel()
	return nil
}
