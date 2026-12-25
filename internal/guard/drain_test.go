package guard

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// verifyRuns is fakeRuns with the progress notes the verify tier sends.
type verifyRuns struct{ *fakeRuns }

func (verifyRuns) ProgressAttrs(context.Context, model.RunID, string, string, model.Attrs) error {
	return nil
}

// stepRunner runs a verify step until the test releases it.
type stepRunner struct{ started, release chan struct{} }

func (s *stepRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if cmd.Argv[0] == "git" { // the test-first history read answers no commit
		return runtime.Result{}, nil
	}
	s.started <- struct{}{}
	<-s.release
	return runtime.Result{}, nil
}

// TestPushGuardInADrain covers SCENARIOS RP-56 with the real verify service behind the push guard.
func TestPushGuardInADrain(t *testing.T) {
	setup := func(t *testing.T) (*rig, *stepRunner, *drain.State) {
		t.Helper()
		r, ds := newRig(t), drain.New()
		steps := &stepRunner{started: make(chan struct{}, 1), release: make(chan struct{})}
		svc, err := verify.New(verify.Deps{Config: config.Config{Projects: []config.Project{{Name: testProject,
			Base: testBase, Verify: []config.VerifyStep{{Name: stepUnit, Run: "make test"}}}}},
			Runs: verifyRuns{r.runs}, Runner: steps, Clock: clock.NewManual(time.Time{}), Leases: verify.NewLeases(),
			InFlight: ds, OnHost: onHost, Tree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
				return testTree, true, nil
			}})
		if err != nil {
			t.Fatal(err)
		}
		r.svc.d.Verify = svc
		return r, steps, ds
	}

	t.Run("RP-56_a_push_in_the_hold_is_denied_and_runs_no_step", func(t *testing.T) {
		r, steps, ds := setup(t)
		end, err := ds.BeginVerify("other")
		if err != nil {
			t.Fatal(err)
		}
		defer end()
		ds.Start()
		ans := r.command(t, "git push")
		if !ans.Deny || !strings.Contains(ans.Reason, drain.ErrDraining.Error()) {
			t.Errorf("answer = %+v, want a denial with the drain's text", ans)
		}
		if len(steps.started) != 0 {
			t.Error("a verify step ran in the hold")
		}
	})

	t.Run("RP-56_a_guard_verify_in_flight_keeps_the_hold_until_its_step_ended", func(t *testing.T) {
		r, steps, ds := setup(t)
		answers := make(chan faninmcp.HookAnswer, 1)
		go func() {
			ans, err := r.svc.Command(t.Context(), testRun, testToken, "git push")
			if err != nil {
				t.Errorf("Command: %v", err)
			}
			answers <- ans
		}()
		<-steps.started
		ds.Start()
		if ds.On() || !ds.Draining() {
			t.Error("the drain did not wait for the push guard's verify")
		}
		close(steps.release)
		if ans := <-answers; ans.Deny {
			t.Errorf("answer = %+v, want the push let through: its verify passed", ans)
		}
		if !ds.On() {
			t.Error("the hold did not become the drain when the step ended")
		}
	})
}
