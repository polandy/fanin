package sched

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// stepHold holds the first call of a fake until release is closed; entered is closed once that call came.
type stepHold struct{ entered, release chan struct{} }

func newStepHold() *stepHold {
	return &stepHold{entered: make(chan struct{}), release: make(chan struct{})}
}

// first blocks the first call and lets every later one through.
func (h *stepHold) first() {
	select {
	case <-h.entered:
	default:
		close(h.entered)
		<-h.release
	}
}

// heldTidy is a hygiene that holds its first call on head2 and leaves every other head alone.
type heldTidy struct {
	fakeHygiene
	hold *stepHold
}

func (f *heldTidy) Tidy(ctx context.Context, p config.Project, t model.Task, head forge.PR) (hygiene.Report, error) {
	if head.HeadSHA != headSecond {
		return hygiene.Report{}, nil
	}
	f.hold.first()
	return f.fakeHygiene.Tidy(ctx, p, t, head)
}

// heldScopes is a scope check whose first post on head2 is held and green; every other post is the fake's.
type heldScopes struct {
	*fakeScopes
	hold *stepHold
}

func (f heldScopes) PostScope(ctx context.Context, p config.Project, pr int, head string, t model.Task) (scope.Verdict, error) {
	if head != headSecond {
		return f.fakeScopes.PostScope(ctx, p, pr, head, t)
	}
	f.hold.first()
	return scope.Verdict{State: forge.StatusSuccess}, nil
}

// pushDuring shows head on the forge while the step hold holds is in flight, waits until the loop took it and lets
// the step go on.
func (r *mergeRig) pushDuring(hold *stepHold, head forge.PR) {
	r.t.Helper()
	r.untilOff(func() bool {
		select {
		case <-hold.entered:
			return true
		default:
			return false
		}
	})
	r.f.answer(head)
	r.headSeen(projAlpha, headBranch)
	r.untilOff(func() bool { return r.f.prReads() > 0 && r.s.background.Load() == 1 })
	r.onLoop(func(context.Context) {})
	close(hold.release)
}

// see SCENARIOS GH-104
func TestNewerHeadDuringStep(t *testing.T) {
	// setup holds the scope step of head2, whose files are inside the scope; files are those of any other head.
	setup := func(t *testing.T, remote string, files []string) (*mergeRig, *fakeScopes, *stepHold) {
		hold := newStepHold()
		var sc *fakeScopes
		r, _ := carriedRig(t, files, true, remote, nil, func(r *mergeRig) {
			sc = r.scopes.(*fakeScopes)
			r.scopes = heldScopes{fakeScopes: sc, hold: hold}
		})
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		return r, sc, hold
	}
	passes := func(r *mergeRig) {
		for range 3 {
			r.drained()
			r.advance(ReconcileEvery)
		}
		r.drained()
	}
	scoped := func(sc *fakeScopes, sha string) bool {
		return slices.ContainsFunc(sc.posted(), func(c scopeCall) bool { return c.Head == sha })
	}

	for _, tc := range []struct{ name, remote string }{
		{"GH-104_a_head_outside_the_scope_pushed_during_a_carried_heads_step_asks_and_never_merges", headSecond},
		{"GH-104_a_head_outside_the_scope_pushed_during_a_pushed_heads_step_asks_and_never_merges", headFirst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, sc, hold := setup(t, tc.remote, plainFiles)
			r.pushDuring(hold, headed(greenPR(), headThird))
			passes(r)
			if !scoped(sc, headThird) {
				t.Error("fanin/scope never posted on head3")
			}
			if got := r.task("a1").State; got != model.TaskNeedsOwner {
				t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
			}
			if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
				t.Errorf("questions = %q, want the scope question", got)
			} else if q := r.scopeQuestion("a1"); !slices.Equal(q.WidenPaths, plainFiles) {
				t.Errorf("widen_paths = %q, want %q", q.WidenPaths, plainFiles)
			}
			if got := r.startsAt(headSecond) + r.startsAt(headThird); got != 0 {
				t.Errorf("gate starts = %q, want none on head2 or head3", r.events("a1", model.EventGateStarted))
			}
		})
	}

	t.Run("GH-104_a_head_inside_the_scope_pushed_during_a_step_is_checked_and_gated_once", func(t *testing.T) {
		r, sc, hold := setup(t, headSecond, nil)
		r.pushDuring(hold, headed(pendingPR(), headThird))
		r.until(r.taskIn("a1", model.TaskGating))
		passes(r)
		if !scoped(sc, headThird) {
			t.Error("fanin/scope never posted on head3")
		}
		if x, y := r.startsAt(headSecond), r.startsAt(headThird); x != 0 || y != 1 {
			t.Errorf("gate starts on head2 = %d, head3 = %d, want 0 and 1", x, y)
		}
		if got := r.run(RunID("a1", 2)).State; got != model.RunReported {
			t.Errorf("run that pushed head3 = %s, want %s", got, model.RunReported)
		}
		r.wantNoQuestion()
	})

	t.Run("GH-105_the_push_of_fanind_own_base_merge_seen_during_its_step_is_no_newer_head", func(t *testing.T) {
		hold := newStepHold()
		hy := &heldTidy{hold: hold}
		r, run := carriedRig(t, nil, false, headSecond, nil, func(r *mergeRig) { r.hygiene = hy })
		hy.setReport(hygiene.Report{Merged: true})
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.pushDuring(hold, headed(pendingPR(), headThird))
		r.until(r.taskIn("a1", model.TaskGating))
		passes(r)
		if got := r.startsAt(headThird); got != 1 {
			t.Errorf("gate starts on head3 = %d, want 1", got)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("fresh run = %s, want %s", got, model.RunWorking)
		}
		if got := len(hy.tidied()); got != 1 {
			t.Errorf("hygiene passes on head2 = %d, want 1", got)
		}
	})
}
