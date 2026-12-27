package gate_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// see SCENARIOS GH-56
func TestStartupFailureIsAForgeOutage(t *testing.T) {
	codeql := check("CodeQL", forge.CheckSuccess, 0)
	ready := review(forge.CheckSuccess, 1, "")
	tg := githubTarget()
	tg.Required = []string{ciCheck}
	outage := redAt(gate.CauseOutage, "forge CI outage: workflow runs 7, 8 ended in startup_failure on "+headSHA)
	t.Run("GH-56_an_active_run_beside_a_startup_failure_keeps_waiting", func(t *testing.T) {
		f := answer(openPR(codeql, ready))
		f.runs = &forge.RunState{Active: true, StartupFailed: []int64{7}}
		step, _ := drive(t, f, limits(), tg)
		if step.Result.Cause == gate.CauseOutage {
			t.Fatalf("final %v, want no outage while a run is active", step.Result)
		}
	})
	t.Run("GH-56_required_checks_absent_after_startup_failure_end_red_outage_at_once", func(t *testing.T) {
		f := answer(openPR(codeql, ready))
		f.runs = &forge.RunState{StartupFailed: []int64{7, 8}}
		step, armed := drive(t, f, limits(), tg)
		if diff := cmp.Diff(outage, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
		if len(armed) != 0 {
			t.Errorf("armed %v, want the outage at the first read", armed)
		}
	})
	t.Run("GH-118_an_outage_keeps_the_missing_full_checks", func(t *testing.T) {
		f := answer(openPR(ready))
		f.runs = &forge.RunState{StartupFailed: []int64{7}}
		got := mustRead(t, f, fullTarget())
		wantFull(t, got, gate.Red, false, false, chkE2E, chkRender)
		if got.Cause != gate.CauseOutage {
			t.Errorf("cause %q, want %q", got.Cause, gate.CauseOutage)
		}
	})
	t.Run("GH-56_a_head_without_any_check_after_startup_failure_is_an_outage", func(t *testing.T) {
		f := answer(openPR(ready))
		f.runs = &forge.RunState{StartupFailed: []int64{7, 8}}
		step, _ := drive(t, f, limits(), githubTarget())
		if diff := cmp.Diff(outage, step.Result); diff != "" || step.Err != nil {
			t.Fatalf("final (-want +got):\n%s err %v", diff, step.Err)
		}
	})
}
