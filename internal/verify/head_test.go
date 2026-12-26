package verify

import (
	"errors"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS RP-60: Head reads the commit of the run's worktree; a wrong token, an unknown project, a run without
// a worktree and a failed git read are errors, never a head.
func TestRP60Head(t *testing.T) {
	headArgv := []string{gitProgram, "-C", testTree, gitRevParse, gitVerify, HeadRef}
	t.Run("reads_the_head", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(headArgv, testutil.Reply{Stdout: "abc123\n"})
		s := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{flightRun: projAlpha}),
			project(projAlpha, "", lint))
		if got, err := s.Head(t.Context(), flightRun, testToken); err != nil || got != "abc123" {
			t.Errorf("Head = %q, %v; want abc123", got, err)
		}
	})
	t.Run("git_fails", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(headArgv, testutil.Reply{ExitCode: 128})
		s := newService(t, r, clock.NewManual(time.Time{}), runsOf(map[model.RunID]string{flightRun: projAlpha}),
			project(projAlpha, "", lint))
		if _, err := s.Head(t.Context(), flightRun, testToken); err == nil {
			t.Error("Head of a failed git read = nil error")
		}
	})
	t.Run("wrong_token", func(t *testing.T) {
		s := newService(t, testutil.NewRecordingRunner(t), clock.NewManual(time.Time{}),
			runsOf(map[model.RunID]string{flightRun: projAlpha}), project(projAlpha, "", lint))
		if _, err := s.Head(t.Context(), flightRun, "other"); !errors.Is(err, errStale) {
			t.Errorf("Head = %v, want the token refusal", err)
		}
	})
	t.Run("unknown_project", func(t *testing.T) {
		s := newService(t, testutil.NewRecordingRunner(t), clock.NewManual(time.Time{}),
			runsOf(map[model.RunID]string{flightRun: "gone"}), project(projAlpha, "", lint))
		if _, err := s.Head(t.Context(), flightRun, testToken); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("Head = %v, want ErrNotConfigured", err)
		}
	})
	t.Run("no_worktree", func(t *testing.T) {
		p := project(projAlpha, "", lint)
		p.WorkerKind = intake.KindOpencode
		s := newService(t, testutil.NewRecordingRunner(t), clock.NewManual(time.Time{}),
			runsOf(map[model.RunID]string{flightRun: projAlpha}), p)
		if _, err := s.Head(t.Context(), flightRun, testToken); !errors.Is(err, ErrNoWorktree) {
			t.Errorf("Head = %v, want ErrNoWorktree", err)
		}
	})
}
