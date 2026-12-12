package herdr_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/herdr"
	"github.com/polandy/fanin/internal/safego"
)

// pasted is claude's input line for the long prompt herdr pasted.
const pasted = "[Pasted text #1 +36 lines]"

// spawnFake is a paneFake that also answers the workspace, tab, start and close calls of a Start.
type spawnFake struct {
	*paneFake
	closed int
}

func (s *spawnFake) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	switch strings.Join(cmd.Argv[1:3], " ") {
	case "workspace list":
		return out(wsList), nil
	case "tab create":
		return out(tabCreated), nil
	case "agent start":
		return out(""), nil
	case "pane close":
		s.closed++
		return out(""), nil
	}
	return s.paneFake.Run(ctx, cmd)
}

// startOn runs Start against fake, serving every wait.
func startOn(t *testing.T, fake *paneFake) (*spawnFake, error) {
	t.Helper()
	sf := &spawnFake{paneFake: fake}
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	f := &fixture{clock: clk, rt: herdr.New(sf, clk, logger, herdr.DefaultConfig())}
	_, _, err := f.start(t, spec)
	return sf, err
}

func TestStartConfirmsSubmit(t *testing.T) {
	t.Run("SP-29_a_dropped_enter_is_retried_without_a_second_paste", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
		// herdr calls the starting claude working while the paste sits in its input box; the prompt's Enter is lost.
		fake.onPrompt = func(p *paneFake) { p.status, p.text = herdr.StatusWorking, screen("", pasted, footer) }
		fake.onEnter = func(p *paneFake) { p.text = screen("✻ Working…", "", footer) }

		sf, err := startOn(t, fake)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if fake.prompts != 1 || fake.enters != 1 {
			t.Errorf("prompts = %d, enters = %d; want one paste and one retried Enter", fake.prompts, fake.enters)
		}
		if sf.closed != 0 {
			t.Errorf("a started run's pane was closed %d times", sf.closed)
		}
	})

	for _, status := range []string{herdr.StatusIdle, herdr.StatusWorking} {
		t.Run("SP-29_a_terminal_that_never_takes_the_enter_fails_the_delivery_"+status, func(t *testing.T) {
			fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
			fake.onPrompt = func(p *paneFake) { p.status, p.text = status, screen("", pasted, footer) }

			sf, err := startOn(t, fake)
			if !errors.Is(err, runtime.ErrPromptRefused) || !errors.Is(err, runtime.ErrNotWorking) {
				t.Fatalf("err = %v, want ErrPromptRefused and ErrNotWorking", err)
			}
			mustContain(t, err, agent, pane, "input box", "status "+status)
			if fake.prompts != 1 || fake.enters != herdr.DefaultWorkChecks-1 {
				t.Errorf("prompts = %d, enters = %d; want 1 and %d", fake.prompts, fake.enters, herdr.DefaultWorkChecks-1)
			}
			if sf.closed != 1 {
				t.Errorf("pane closed %d times, want once", sf.closed)
			}
		})
	}
}

// promptOn runs Prompt against fake, serving every wait, and returns the waits and the error.
func promptOn(t *testing.T, fake *paneFake) ([]time.Duration, error) {
	t.Helper()
	clk := &signalClock{Manual: clock.NewManual(start), waits: make(chan time.Duration)}
	rt := herdr.New(fake, clk, logger, herdr.DefaultConfig())
	done := make(chan error, 1)
	safego.Go(context.Background(), logger, func(ctx context.Context) { done <- rt.Prompt(ctx, want, nudge) })
	var waits []time.Duration
	for {
		select {
		case d := <-clk.waits:
			waits = append(waits, d)
			clk.Advance(d)
		case err := <-done:
			return waits, err
		}
	}
}

func TestPromptConfirmsSubmit(t *testing.T) {
	t.Run("SP-30_a_dropped_enter_of_a_message_is_retried_without_a_second_paste", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
		fake.onPrompt = func(p *paneFake) { p.text = screen("", pasted, footer) }
		fake.onEnter = func(p *paneFake) { p.status, p.text = herdr.StatusWorking, screen("✻ Working…", "", footer) }

		waits, err := promptOn(t, fake)
		if err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		if fake.prompts != 1 || fake.enters != 1 {
			t.Errorf("prompts = %d, enters = %d; want one paste and one retried Enter", fake.prompts, fake.enters)
		}
		if len(waits) != 1 {
			t.Errorf("waits = %v, want one check interval", waits)
		}
	})

	t.Run("SP-30_a_message_never_submitted_is_a_send_error", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: screen("", "", footer)}
		fake.onPrompt = func(p *paneFake) { p.text = screen("", pasted, footer) }

		_, err := promptOn(t, fake)
		if !errors.Is(err, runtime.ErrNotSubmitted) {
			t.Fatalf("err = %v, want ErrNotSubmitted", err)
		}
		mustContain(t, err, agent, pane, "status "+herdr.StatusIdle)
		if fake.prompts != 1 || fake.enters != herdr.DefaultUnsentEnters {
			t.Errorf("prompts = %d, enters = %d; want 1 and %d", fake.prompts, fake.enters, herdr.DefaultUnsentEnters)
		}
	})

	t.Run("AW-48_a_collapsed_paste_in_a_titled_box_gets_enter", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: titledBox("")}
		fake.onPrompt = func(p *paneFake) { p.text = titledBox(pasted) }
		fake.onEnter = func(p *paneFake) { p.status, p.text = herdr.StatusWorking, titledBox("") }

		if _, err := promptOn(t, fake); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		if fake.prompts != 1 || fake.enters != 1 {
			t.Errorf("prompts = %d, enters = %d; want one paste and one Enter", fake.prompts, fake.enters)
		}
	})

	t.Run("AW-48_a_grey_suggestion_in_a_titled_box_gets_no_enter", func(t *testing.T) {
		fake := &paneFake{status: herdr.StatusIdle, text: titledBox("")}
		fake.onPrompt = func(p *paneFake) { p.status, p.text = herdr.StatusIdle, titledBox("yes, write them now") }

		if _, err := promptOn(t, fake); err != nil {
			t.Fatalf("Prompt: %v", err)
		}
		if fake.enters != 0 {
			t.Errorf("enters = %d, want none on a suggestion", fake.enters)
		}
	})
}

// titledBox is claude's input box as a fanin worker (--name) draws it: a titled border, a no-break space after ❯.
func titledBox(input string) string {
	return "⏺ Done.\n\n──────── fanin · fix(runtime): a nudge · fanin-706-1 ─\n❯\u00a0" + input +
		"\n────────────────\n" + footer + "\n"
}
