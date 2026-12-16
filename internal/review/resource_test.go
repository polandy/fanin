package review_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var errRegister = errors.New("store: register review_worktree: injected fault")

func TestReviewResources(t *testing.T) {
	t.Run("SW-6_the_review_worktree_is_registered_and_released_after_its_removal", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		s := newSetup(rr, newForge(nil, []forge.Comment{comment(9, readyBody)}))
		if _, err := s.reviewer().Review(context.Background(), request()); err != nil {
			t.Fatal(err)
		}
		rr.Done()
		want := []model.Resource{{Kind: model.ResourceReviewWorktree, Locator: worktree, Project: project,
			TaskID: reqTask, RunID: reqRun}}
		if diff := cmp.Diff(want, s.events.registered); diff != "" {
			t.Errorf("registered (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{worktree}, s.events.released); diff != "" {
			t.Errorf("released (-want +got):\n%s", diff)
		}
	})

	t.Run("SW-8_a_failed_removal_keeps_the_review_worktree_open_for_the_reaper", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		rr.Expect(addArgv, testutil.Reply{})
		rr.Expect(logArgv, testFirstLog)
		rr.Expect(claudeArgv, testutil.Reply{Stdout: okJSON})
		rr.Expect(removeArgv, testutil.Reply{ExitCode: 1, Stderr: "locked"})
		s := newSetup(rr, newForge(nil, []forge.Comment{comment(9, readyBody)}))
		if _, err := s.reviewer().Review(context.Background(), request()); err == nil {
			t.Error("Review succeeded although the worktree stayed")
		}
		rr.Done()
		if len(s.events.registered) != 1 || len(s.events.released) != 0 {
			t.Errorf("registered %v released %v, want one registered and none released", s.events.registered,
				s.events.released)
		}
	})

	t.Run("SW-10_a_failed_registration_adds_no_review_worktree", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		rr.Expect(fetchArgv, testutil.Reply{})
		rr.Expect(parentsArgv, ownCommit)
		s := newSetup(rr, newForge())
		s.events.regErr = errRegister
		if _, err := s.reviewer().Review(context.Background(), request()); !errors.Is(err, errRegister) {
			t.Errorf("err = %v, want the registration error", err)
		}
		rr.Done()
		if n := len(rr.Calls()); n != 2 {
			t.Errorf("git ran %d times, want only the fetch and the parents read: %q", n, rr.Calls())
		}
	})
}
