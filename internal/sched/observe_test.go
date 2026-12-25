package sched

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

const unknownLimit = 30 * time.Minute

// unreachableRuntime restarts the scheduler with a runtime whose observe fails until it is set right again.
func (h *harness) unreachableRuntime() {
	h.t.Helper()
	h.stop()
	h.reopen()
	h.rt.observeErr = runtime.ErrStatusUnknown
	h.withOwner()
	h.start()
}

func (h *harness) recoverRuntime() {
	h.rt.mu.Lock()
	h.rt.observeErr = nil
	h.rt.mu.Unlock()
}

func TestUnknownStatusIsObservedAgain(t *testing.T) {
	parallel(t)
	t.Run("WD-11_recovers_before_the_limit_and_asks_nothing", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.unreachableRuntime()
		if n := len(h.rt.observes()); n != 1 {
			t.Fatalf("observes after the resume = %d, want 1", n)
		}
		h.advance(ObserveBackoffMin)
		if n := len(h.rt.observes()); n != 2 {
			t.Fatalf("observes after one backoff = %d, want 2", n)
		}
		h.recoverRuntime()
		h.advance(ObserveBackoffMax)
		if n := len(h.rt.observes()); n != 3 {
			t.Fatalf("observes after the runtime recovered = %d, want 3", n)
		}
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.advance(2 * unknownLimit)
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %v, want none for a status that recovered", qs)
		}
		h.alive(run)
		if n := len(h.rt.observes()); n != 3 {
			t.Errorf("observes = %d, want 3: a read status is not observed again", n)
		}
	})

	t.Run("WD-11_never_recovers_asks_once_and_ends_no_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.unreachableRuntime()
		for range unknownLimit/time.Minute - 1 {
			h.advance(time.Minute)
		}
		if n := len(h.rt.observes()); n < 3 {
			t.Errorf("observes = %d, want it retried with a backoff", n)
		}
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Fatalf("open questions before the limit = %v, want none", qs)
		}
		h.advance(time.Minute)
		qs := h.openQuestions()
		if len(qs) != 1 {
			t.Fatalf("open questions at the limit = %v, want one", qs)
		}
		q := qs[0]
		if q.TaskID != run.TaskID || q.RunID != run.ID || q.Kind != model.QuestionTool ||
			!strings.Contains(q.Question, string(run.TaskID)) || !strings.Contains(q.Question, "slot 1") {
			t.Errorf("question = %+v, want one for %s and its slot 1", q, run.TaskID)
		}
		if got := h.task(run.TaskID).State; got != model.TaskNeedsOwner {
			t.Errorf("task = %s, want needs_owner", got)
		}
		h.advance(unknownLimit)
		if qs := h.openQuestions(); len(qs) != 1 {
			t.Errorf("open questions after more waiting = %v, want still one", qs)
		}
		if got := h.run(run.ID).State; got.Terminal() {
			t.Errorf("run = %s, want it alive: no run ends on an unreadable status", got)
		}
		if n := len(h.rt.stops()); n != 0 {
			t.Errorf("stops = %d, want none", n)
		}
	})

	t.Run("WD-11_stream_ends_asks_again_only_after_the_status_was_read_and_lost", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.closeFeed(run.Worker.Agent)
		h.advance(unknownLimit)
		if qs := h.openQuestions(); len(qs) != 1 {
			t.Fatalf("open questions after the stream ended = %v, want one", qs)
		}
		h.advance(unknownLimit)
		if qs := h.openQuestions(); len(qs) != 1 {
			t.Fatalf("open questions after more waiting = %v, want still one", qs)
		}
		h.rt.mu.Lock()
		h.rt.feeds[run.Worker.Agent] = nil
		h.rt.mu.Unlock()
		seen := len(h.rt.observes())
		for len(h.rt.observes()) == seen {
			h.advance(ObserveBackoffMax)
		}
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.closeFeed(run.Worker.Agent)
		h.advance(unknownLimit)
		if qs := h.openQuestions(); len(qs) != 2 {
			t.Errorf("open questions after the status was read and lost again = %v, want two", qs)
		}
		if got := h.run(run.ID).State; got.Terminal() {
			t.Errorf("run = %s, want it alive: no run ends on an unreadable status", got)
		}
		if n := len(h.rt.stops()); n != 0 {
			t.Errorf("stops = %d, want none", n)
		}
	})
}

// see SCENARIOS WD-11
func TestStoppedFakeObserverLeavesTheEvent(t *testing.T) {
	const tries = 64 // the select of a stopped observer picks the event or the stop at random
	for range tries {
		synctest.Test(t, func(t *testing.T) { // a lost event is a deadlock of the bubble, reported at once
			rt := newFakeRuntime()
			h := runtime.RunHandle{Agent: "a1"}
			feed := rt.feed(h.Agent)
			go func() { feed <- idle() }()
			synctest.Wait()
			stopped, stop := context.WithCancel(t.Context())
			stop()
			old, err := rt.Observe(stopped, h)
			if err != nil {
				t.Fatal(err)
			}
			if ev, ok := <-old; ok {
				t.Fatalf("a stopped observer passed %v on, want it left to the next one", ev)
			}
			next, err := rt.Observe(t.Context(), h)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := <-next; !ok {
				t.Error("the next observer ended without the event")
			}
		})
	}
}

// relayTries repeats the post's random pick between a ready loop and an ended ctx.
const relayTries = 100

func TestRelay(t *testing.T) {
	// relay runs one observation whose stream holds one event and ends; the buffered done is a loop ready to take a post.
	relay := func(ctx context.Context) int {
		s := &Scheduler{done: make(chan func(context.Context), 2)}
		ch := make(chan runtime.RunEvent, 1)
		ch <- idle()
		close(ch)
		s.relay(ctx, &watch{}, 0, ch)
		return len(s.done)
	}

	t.Run("WD-11_a_running_observation_posts_its_events_and_its_end", func(t *testing.T) {
		if n := relay(t.Context()); n != 2 {
			t.Errorf("posts = %d, want the event and the end", n)
		}
	})

	t.Run("WD-11_a_stopped_observation_posts_nothing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		for range relayTries {
			if n := relay(ctx); n != 0 {
				t.Fatalf("posts = %d, want none after the stop", n)
			}
		}
	})
}
