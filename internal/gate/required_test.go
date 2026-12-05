package gate_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// see SCENARIOS GH-27
func TestRequiredCheckNeverRan(t *testing.T) {
	codeql := check("CodeQL", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 1, "")
	t.Run("GH-27_a_required_check_absent_on_the_head_is_pending_never_green", func(t *testing.T) {
		got := mustRead(t, answer(openPR(codeql, ready)), at(githubTarget(), 2, ciCheck, "render"))
		want := requiredFor(ciCheck, "render")
		want.Head = headSHA
		got.Pending = nil
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-27_absent_past_required_wait_is_the_named_hold", func(t *testing.T) {
		tg := githubTarget()
		tg.Required = []string{ciCheck, "render"}
		step, armed := drive(t, answer(openPR(codeql, ready)), limits(), tg)
		want := redFor(gate.CauseUnposted, "required checks ci, render never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if last := armed[len(armed)-1].DueAt.Sub(start); last > 16*time.Minute {
			t.Errorf("held until %s, want the 15m required_wait", last)
		}
	})
	t.Run("GH-27_one_absent_check_is_named_singular", func(t *testing.T) {
		tg := githubTarget()
		tg.Required = []string{ciCheck}
		step, _ := drive(t, answer(openPR(codeql, ready)), limits(), tg)
		want := redFor(gate.CauseUnposted, "required check ci never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" {
			t.Errorf("final (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS GH-29
func TestRequiredCheckWhileRunActive(t *testing.T) {
	codeql := check("CodeQL", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 1, "")
	tg := githubTarget()
	tg.Required = []string{ciCheck}
	t.Run("GH-29_an_active_run_holds_the_gate_past_required_wait_from_its_last_activity", func(t *testing.T) {
		f := answer(openPR(codeql, ready))
		f.runs = &forge.RunState{Active: true, LastActivity: start.Add(10 * time.Minute)}
		step, armed := drive(t, f, limits(), tg)
		want := redFor(gate.CauseUnposted, "required check ci never started on "+headSHA)
		want.Head = headSHA
		if diff := cmp.Diff(want, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if last := armed[len(armed)-1].DueAt.Sub(start); last < 25*time.Minute-gate.WatchInterval {
			t.Errorf("held until %s, want 15m required_wait after the last run activity at 10m", last)
		}
	})
	t.Run("GH-29_a_finished_run_does_not_extend_required_wait", func(t *testing.T) {
		f := answer(openPR(codeql, ready))
		f.runs = &forge.RunState{LastActivity: start.Add(10 * time.Minute)}
		_, armed := drive(t, f, limits(), tg)
		if last := armed[len(armed)-1].DueAt.Sub(start); last > 16*time.Minute {
			t.Errorf("held until %s, want the 15m required_wait", last)
		}
	})
	t.Run("GH-29_an_unreadable_run_list_is_an_error_not_a_verdict", func(t *testing.T) {
		f := answer(openPR(codeql, ready))
		f.runs = &forge.RunState{}
		f.runsErr = forge.ErrNetwork
		if _, err := gate.Read(t.Context(), f, tg); !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("Read err = %v, want gate.ErrUnreadable", err)
		}
	})
}
