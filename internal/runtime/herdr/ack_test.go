package herdr_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
)

// fakeAcks is the store's newest liveness beat of the run, as the test sets it.
type fakeAcks struct {
	mu sync.Mutex
	at time.Time
	ok bool
}

func (f *fakeAcks) LastSeen(_ context.Context, _ model.RunID, _ ...model.TelemetryKind) (time.Time, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.at, f.ok, nil
}

func (f *fakeAcks) beat(at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at, f.ok = at, true
}

// halfNudge is the start of nudge left inline in the box: a paste claude did not collapse.
const halfNudge = "your PR has"

// ackPolls is how many polls one AckWait spans.
var ackPolls = int(runtime.DefaultAckWait / poll)

// observeAcked sends nudge to an agent in status showing text, then starts Observe with acks as the beat reader.
func observeAcked(t *testing.T, acks *fakeAcks, status, text string) *obs {
	t.Helper()
	fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	cfg := herdr.DefaultConfig()
	cfg.Acks = acks
	rt := herdr.New(fake, clk, logger, cfg)
	if err := rt.Prompt(t.Context(), want, nudge); err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	fake.set(status, text)
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := rt.Observe(ctx, want)
	if err != nil {
		cancel()
		t.Fatalf("Observe: %v", err)
	}
	o := &obs{t: t, fake: fake, clk: clk, rt: rt, ch: ch, cancel: cancel}
	t.Cleanup(o.stop)
	o.settle()
	return o
}

func (o *obs) stalls() []runtime.RunEvent {
	var out []runtime.RunEvent
	for _, ev := range o.got {
		if ev.Type == runtime.RunEventStalled {
			out = append(out, ev)
		}
	}
	return out
}

func (o *obs) counts() (prompts, enters int) {
	o.fake.mu.Lock()
	defer o.fake.mu.Unlock()
	return o.fake.prompts, o.fake.enters
}

// idleBox is an idle claude whose box is empty.
var idleBox = screen("⏺ Done.", "", footer)

func TestObserveAcknowledgement(t *testing.T) {
	t.Run("AW-62_a_beat_after_the_send_acknowledges_the_nudge", func(t *testing.T) {
		acks := &fakeAcks{at: start.Add(-time.Hour), ok: true}
		o := observeAcked(t, acks, herdr.StatusIdle, idleBox)
		acks.beat(start.Add(time.Second))
		o.tick(3 * ackPolls)
		if prompts, _ := o.counts(); prompts != 1 {
			t.Errorf("prompts = %d, want no re-send of an acknowledged nudge", prompts)
		}
		if s := o.stalls(); len(s) != 0 {
			t.Errorf("stalls = %+v, want none", s)
		}
	})

	t.Run("AW-62_an_unacknowledged_nudge_is_re_sent_once", func(t *testing.T) {
		acks := &fakeAcks{at: start.Add(-time.Hour), ok: true}
		o := observeAcked(t, acks, herdr.StatusIdle, idleBox)
		o.tick(ackPolls - 1)
		if prompts, _ := o.counts(); prompts != 1 {
			t.Fatalf("prompts = %d before AckWait, want 1", prompts)
		}
		o.tick(1)
		if prompts, _ := o.counts(); prompts != 2 {
			t.Fatalf("prompts = %d after AckWait, want one re-send", prompts)
		}
		acks.beat(o.clk.Now())
		o.tick(3 * ackPolls)
		if prompts, _ := o.counts(); prompts != 2 {
			t.Errorf("prompts = %d, want the acknowledged re-send to stay the last", prompts)
		}
		if s := o.stalls(); len(s) != 0 {
			t.Errorf("stalls = %+v, want none after the acknowledged re-send", s)
		}
	})
}

func TestObserveUnacknowledged(t *testing.T) {
	t.Run("AW-62_unacknowledged_twice_is_one_unacknowledged_stall", func(t *testing.T) {
		acks := &fakeAcks{at: start.Add(-time.Hour), ok: true}
		o := observeAcked(t, acks, herdr.StatusIdle, idleBox)
		o.tick(2*ackPolls - 1)
		if s := o.stalls(); len(s) != 0 {
			t.Fatalf("stalled before the re-send's window: %+v", s)
		}
		o.tick(1)
		s := o.stalls()
		if len(s) != 1 || s[0].Reason != runtime.StallUnacked || s[0].Tail == "" || s[0].Unsent {
			t.Fatalf("stalls = %+v, want one %q stall with the tail", s, runtime.StallUnacked)
		}
		o.tick(3 * ackPolls)
		if prompts, _ := o.counts(); prompts != 2 || len(o.stalls()) != 1 {
			t.Errorf("prompts = %d, stalls = %d; want one re-send and one stall", prompts, len(o.stalls()))
		}
	})

	t.Run("AW-62_a_run_that_never_beat_is_not_checked", func(t *testing.T) {
		o := observeAcked(t, &fakeAcks{}, herdr.StatusIdle, idleBox)
		o.tick(3 * ackPolls)
		if prompts, _ := o.counts(); prompts != 1 || len(o.stalls()) != 0 {
			t.Errorf("prompts = %d, stalls = %+v; want neither for a run without beats", prompts, o.stalls())
		}
	})
}

func TestObserveAckWaits(t *testing.T) {
	t.Run("AW-62_nothing_is_re_sent_into_a_dialog", func(t *testing.T) {
		acks := &fakeAcks{at: start.Add(-time.Hour), ok: true}
		dialog := "Do you want to proceed?\n❯ 1. Yes\n  2. No\n"
		o := observeAcked(t, acks, herdr.StatusBlocked, dialog)
		o.tick(3 * ackPolls)
		if prompts, _ := o.counts(); prompts != 1 || len(o.stalls()) != 0 {
			t.Errorf("prompts = %d, stalls = %+v; want neither while a dialog shows", prompts, o.stalls())
		}
	})

	t.Run("AW-63_a_half_paste_gets_no_enter_and_one_paste_broken_stall", func(t *testing.T) {
		acks := &fakeAcks{at: start.Add(-time.Hour), ok: true}
		o := observeAcked(t, acks, herdr.StatusIdle, screen("⏺ Done.", halfNudge, footer))
		o.tick(3 * ackPolls)
		s := o.stalls()
		if len(s) != 1 || s[0].Reason != runtime.StallPasteBroken || s[0].Unsent {
			t.Fatalf("stalls = %+v, want one %q stall without Unsent", s, runtime.StallPasteBroken)
		}
		if prompts, enters := o.counts(); prompts != 1 || enters != 0 {
			t.Errorf("prompts = %d, enters = %d; want no Enter and no second paste on a half paste", prompts, enters)
		}
	})
}

func TestPromptPasteCheck(t *testing.T) {
	t.Run("AW-63_a_half_paste_is_ErrPasteBroken_without_an_enter", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
		fake.onPrompt = func(p *paneFake) { p.text = screen("", halfNudge, footer) }

		waits, err := promptOn(t, fake)
		if !errors.Is(err, runtime.ErrPasteBroken) || errors.Is(err, runtime.ErrNotSubmitted) {
			t.Fatalf("err = %v, want ErrPasteBroken and not ErrNotSubmitted", err)
		}
		mustContain(t, err, agent, pane)
		if fake.prompts != 1 || fake.enters != 0 {
			t.Errorf("prompts = %d, enters = %d; want one paste and no Enter", fake.prompts, fake.enters)
		}
		if len(waits) != herdr.DefaultUnsentEnters {
			t.Errorf("waits = %v, want %d looks for the rest of the paste", waits, herdr.DefaultUnsentEnters)
		}
	})
}

func TestPromptPasteCompletes(t *testing.T) {
	t.Run("AW-63_a_paste_that_completes_gets_enter", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
		fake.onPrompt = func(p *paneFake) { p.text = screen("", halfNudge, footer) }
		looks := 0
		fake.onRead = func(p *paneFake) {
			if looks++; looks == 2 {
				p.text = screen("", nudge, footer)
			}
		}
		fake.onEnter = func(p *paneFake) { p.status, p.text = herdr.StatusWorking, screen("✻ Working…", "", footer) }

		if _, err := promptOn(t, fake); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		if fake.prompts != 1 || fake.enters != 1 {
			t.Errorf("prompts = %d, enters = %d; want one paste and one Enter once it is whole", fake.prompts, fake.enters)
		}
	})

	t.Run("AW-63_a_half_paste_at_start_gets_no_enter", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
		fake.onPrompt = func(p *paneFake) { p.text = screen("", "do the", footer) }

		_, err := startOn(t, fake)
		if !errors.Is(err, runtime.ErrNotWorking) || !errors.Is(err, runtime.ErrPasteBroken) {
			t.Fatalf("err = %v, want ErrNotWorking and ErrPasteBroken", err)
		}
		if fake.prompts != 1 || fake.enters != 0 {
			t.Errorf("prompts = %d, enters = %d; want one paste and no Enter", fake.prompts, fake.enters)
		}
	})
}
