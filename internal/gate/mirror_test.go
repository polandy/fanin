package gate_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/scope"
)

var errMirrorDown = errors.New("checkout failed")

// fakeMirror answers Run with res or err and records each call.
type fakeMirror struct {
	res   gate.MirrorResult
	err   error
	calls []string
}

func (m *fakeMirror) Run(_ context.Context, gotRepo string, gotNumber int, head string) (gate.MirrorResult, error) {
	m.calls = append(m.calls, head)
	if gotRepo != repo || gotNumber != number {
		return gate.MirrorResult{}, forge.ErrNotFound
	}
	return m.res, m.err
}

func mirrorTarget(m gate.Mirror) gate.Target {
	t := giteaTarget()
	t.Mirror = m
	return t
}

// mirrorPR is an open PR whose forge CI is red and whose review passed: the mirror alone judges CI.
func mirrorPR(extra ...forge.Check) forge.PR {
	return openPR(append([]forge.Check{check("ci", forge.CheckFailure, 0), review(forge.CheckSuccess, 1, "")}, extra...)...)
}

// see SCENARIOS GT-11
func TestGiteaMirrorVerdicts(t *testing.T) {
	t.Run("GT-11_a_passing_mirror_with_a_ready_review_is_green_whatever_the_forge_checks_say", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		f := answer(mirrorPR())
		got := mustRead(t, f, mirrorTarget(m))
		want := gate.Result{Verdict: gate.Green, Title: title, Head: headSHA, Reviewer: gate.ReviewContext}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{headSHA}, m.calls); diff != "" {
			t.Errorf("mirror calls (-want +got):\n%s", diff)
		}
		if f.fileCall != 1 {
			t.Errorf("Files calls = %d, want 1 for the protected paths: a mirror verdict needs no docs-or-code split", f.fileCall)
		}
	})
	t.Run("GT-11_a_failing_mirror_is_red_ci_with_the_log", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Log: "FAIL internal/x"}}
		got := mustRead(t, answer(mirrorPR()), mirrorTarget(m))
		want := redFor(gate.CauseCI, "failed: "+gate.MirrorCheck+" failure", "mirror log: FAIL internal/x")
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("Read (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-11_a_passing_mirror_without_a_review_is_red_no_review", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		got := mustRead(t, answer(openPR(check("ci", forge.CheckSuccess, 0))), mirrorTarget(m))
		if got.Verdict != gate.Red || got.Cause != gate.CauseNoReview {
			t.Errorf("Read = %+v, want RED with cause %s", got, gate.CauseNoReview)
		}
	})
	t.Run("GT-11_a_review_that_is_not_ready_is_red_review", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		pr := openPR(review(forge.CheckFailure, 1, "blockers"))
		got := mustRead(t, answer(pr), mirrorTarget(m))
		if got.Verdict != gate.Red || got.Cause != gate.CauseReview {
			t.Errorf("Read = %+v, want RED with cause %s", got, gate.CauseReview)
		}
	})
	t.Run("GT-11_a_failed_scope_status_still_holds_the_gate", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		got := mustRead(t, answer(mirrorPR(check(scope.Context, forge.CheckFailure, 1))), mirrorTarget(m))
		if got.Verdict != gate.Red || got.Cause != gate.CauseCI {
			t.Errorf("Read = %+v, want RED with cause %s", got, gate.CauseCI)
		}
	})
	t.Run("GT-11_a_target_without_a_mirror_keeps_the_forge_verdicts", func(t *testing.T) {
		f := answer(openPR(check("ci", forge.CheckSuccess, 0)))
		f.files = []string{mainGo}
		got := mustRead(t, f, giteaTarget())
		if got.Verdict != gate.GreenCode {
			t.Errorf("Read = %s, want %s", got.Verdict, gate.GreenCode)
		}
	})
}

// see SCENARIOS GT-12
func TestGiteaMirrorFailures(t *testing.T) {
	t.Run("GT-12_a_mirror_that_cannot_run_is_an_error_never_a_verdict", func(t *testing.T) {
		m := &fakeMirror{err: errMirrorDown}
		got, err := gate.Read(context.Background(), answer(mirrorPR()), mirrorTarget(m))
		if !errors.Is(err, gate.ErrUnreadable) || !errors.Is(err, errMirrorDown) {
			t.Fatalf("Read err = %v, want gate.ErrUnreadable wrapping the mirror error", err)
		}
		if diff := cmp.Diff(gate.Result{}, got); diff != "" {
			t.Errorf("an unrunnable mirror gave a verdict (-want +got):\n%s", diff)
		}
	})
	t.Run("GT-12_a_closed_PR_or_a_conflict_runs_no_mirror", func(t *testing.T) {
		for name, edit := range map[string]func(*forge.PR){
			"closed":     func(pr *forge.PR) { pr.State = forge.StateClosed },
			"wrong_base": func(pr *forge.PR) { pr.BaseBranch = "release" },
			"conflict":   func(pr *forge.PR) { pr.Mergeable = forge.MergeableConflicted },
		} {
			t.Run(name, func(t *testing.T) {
				m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
				pr := mirrorPR()
				edit(&pr)
				got := mustRead(t, answer(pr), mirrorTarget(m))
				if got.Verdict != gate.Red {
					t.Errorf("Read = %s, want RED", got.Verdict)
				}
				if len(m.calls) != 0 {
					t.Errorf("mirror calls = %v, want none for a PR that cannot merge", m.calls)
				}
			})
		}
	})
	t.Run("GT-12_an_unreadable_PR_runs_no_mirror", func(t *testing.T) {
		m := &fakeMirror{res: gate.MirrorResult{Passed: true}}
		_, err := gate.Read(context.Background(), failing(forge.ErrUnreadable), mirrorTarget(m))
		if !errors.Is(err, gate.ErrUnreadable) {
			t.Fatalf("Read err = %v, want gate.ErrUnreadable", err)
		}
		if len(m.calls) != 0 {
			t.Errorf("mirror calls = %v, want none", m.calls)
		}
	})
}
