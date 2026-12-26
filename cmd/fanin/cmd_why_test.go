package main

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// TestWhyCommand prints the one sentence of GET /api/v1/tasks/{id}/why (SCENARIOS ST-7).
func TestWhyCommand(t *testing.T) {
	t.Run("ST-7_why_prints_the_sentence", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, "why", "a1")
		if code != cli.ExitOK || !strings.HasPrefix(out, "task a1 waits for the owner's answer to question ") ||
			strings.Count(out, "\n") != 1 {
			t.Errorf("exit %d, stdout %q, stderr %q; want the one owner-question sentence", code, out, errOut)
		}
	})
	t.Run("ST-7_unknown_task_is_an_error", func(t *testing.T) {
		_, _, url := startOwnerDaemon(t)
		code, out, errOut := ownerRun(t, url, "why", "nope")
		if code != cli.ExitError || out != "" || !strings.Contains(errOut, "404") {
			t.Errorf("exit %d, stdout %q, stderr %q; want an error naming the 404", code, out, errOut)
		}
	})
	t.Run("ST-7_why_needs_one_task", func(t *testing.T) {
		code, _, errOut := ownerRun(t, "http://127.0.0.1:1", "why")
		if code != cli.ExitUsage || !strings.Contains(errOut, "fanin why <task>") {
			t.Errorf("exit %d, stderr %q; want a usage error", code, errOut)
		}
	})
}

// see SCENARIOS ST-9
func TestWhyGatePhaseST9(t *testing.T) {
	fixGateClock(t)
	why := func(t *testing.T, w wire.Why, env map[string]string) string {
		t.Helper()
		env[envURL] = serveWhy(t, w)
		code, out, errOut := runArgs(t, defaultRegistry, env, "why", "a1")
		if code != cli.ExitOK {
			t.Fatalf("why = %d, stderr %q", code, errOut)
		}
		return out
	}
	answer := func(phase model.GatePhase, waitsOn string) wire.Why {
		due := gateT0.Add(30 * time.Second)
		return wire.Why{NextLook: &due, ReasonCode: "gate", Sentence: "CI runs: 9 of 12 green.", Gate: &wire.Gate{
			Phase: string(phase), Word: "CI runs", WaitsOn: waitsOn, Since: gateT0.Add(-7 * time.Minute),
			Head:   "bb8b927a1c2d3e4f5",
			Base:   wire.GateBase{State: "behind", Behind: 3},
			CI:     wire.GateCI{State: string(model.GateCIRunning), Green: 9, Total: 12, Open: []string{"unit", "e2e"}, Failed: []string{"lint"}},
			Review: wire.GateReview{State: string(model.GateReviewReady)},
			Turn:   wire.GateTurn{State: string(model.GateTurnQueued), Position: 2, Ahead: "a0"}}}
	}
	t.Run("ST-9_a_gating_task_shows_phase_conditions_and_next_look", func(t *testing.T) {
		want := "a1  CI runs 7 min  head bb8b927\n\n" +
			"CI runs: 9 of 12 green.\n\n" +
			"  up to date   behind 3\n" +
			"  CI           running  9/12 · open: unit, e2e · failed: lint\n" +
			"  review       ready\n" +
			"  merge turn   queued  behind a0\n\n" +
			"who acts: CI\n" +
			"next look: when a check finishes, at the latest in 30 s\n"
		if diff := cmp.Diff(want, why(t, answer(model.GatePhaseCI, "ci"), map[string]string{})); diff != "" {
			t.Errorf("why (-want +got):\n%s", diff)
		}
	})
	t.Run("ST-9_a_narrow_terminal_cuts_the_condition_rows", func(t *testing.T) {
		out := why(t, answer(model.GatePhaseCI, "ci"), map[string]string{envColumns: "10"})
		for _, row := range []string{"  up to date   behind\n", "  CI           running\n", "  merge turn   queued\n"} {
			if !strings.Contains(out, row) {
				t.Errorf("why = %q, want the row %q", out, row)
			}
		}
	})
	t.Run("ST-9_who_acts_and_next_look_follow_the_answer", func(t *testing.T) {
		for _, c := range []struct {
			phase           model.GatePhase
			waitsOn, ending string
		}{
			{model.GatePhaseGo, gate.WaitsOnOwner, "who acts: you\nnext look: after your action\n"},
			{model.GatePhaseUnreadable, "forge", "who acts: the forge\nnext look: at the latest in 30 s\n"},
			{model.GatePhaseFixing, "worker", "who acts: the worker\nnext look: at the latest in 30 s\n"},
			{model.GatePhaseCatchUp, "fanin", "who acts: fanind\nnext look: at the latest in 30 s\n"},
			{model.GatePhaseReview, "review", "who acts: the reviewer\nnext look: at the latest in 30 s\n"},
			{model.GatePhaseHeld, "hold", "who acts: the hold\nnext look: at the latest in 30 s\n"},
			{model.GatePhaseTurn, "merge_turn", "who acts: the merge line\nnext look: at the latest in 30 s\n"},
		} {
			if out := why(t, answer(c.phase, c.waitsOn), map[string]string{}); !strings.HasSuffix(out, c.ending) {
				t.Errorf("%s: why = %q, want it to end with %q", c.waitsOn, out, c.ending)
			}
		}
	})
	t.Run("ST-9_next_look_is_the_armed_timer_or_no_bound", func(t *testing.T) {
		for _, c := range []struct {
			name, ending string
			in           time.Duration
			none         bool
		}{
			{name: "seconds_round_up", in: 1500 * time.Millisecond, ending: "next look: at the latest in 2 s\n"},
			{name: "a_minute", in: time.Minute, ending: "next look: at the latest in 1 min\n"},
			{name: "minutes_round_up", in: 7*time.Minute + time.Second, ending: "next look: at the latest in 8 min\n"},
			{name: "overdue", in: -time.Second, ending: "next look: due now\n"},
			{name: "no_timer", none: true, ending: "who acts: CI\n"},
		} {
			w := answer(model.GatePhaseReview, "ci")
			due := gateT0.Add(c.in)
			if w.NextLook = &due; c.none {
				w.NextLook = nil
			}
			if out := why(t, w, map[string]string{}); !strings.HasSuffix(out, c.ending) {
				t.Errorf("%s: why = %q, want it to end with %q", c.name, out, c.ending)
			}
		}
	})
	t.Run("ST-9_no_head_no_since", func(t *testing.T) {
		w := answer(model.GatePhaseUnreadable, "forge")
		w.Gate.Head, w.Gate.Since = "", time.Time{}
		if out := why(t, w, map[string]string{}); !strings.HasPrefix(out, "a1  CI runs -\n\n") {
			t.Errorf("why = %q, want a header without head", out)
		}
	})
	t.Run("ST-9_without_a_gate_prints_the_sentence_alone", func(t *testing.T) {
		for _, code := range []string{"ready", "gate"} {
			w := wire.Why{ReasonCode: code, Sentence: "task a1 waits."}
			if out := why(t, w, map[string]string{}); out != "task a1 waits.\n" {
				t.Errorf("%s: why = %q, want the sentence alone", code, out)
			}
		}
	})
}
