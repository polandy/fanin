package owner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	goPR      = 7
	fullHeadA = "aaaaaaa1111111111111111111111111111111111"
	fullHeadB = "bbbbbbb2222222222222222222222222222222222"
)

// verdictAt records a green ready verdict of PR goPR at head with reason on t1 in tx.
func verdictAt(ctx context.Context, tx *store.Tx, head string, reason model.GateReason) error {
	return recordVerdict(ctx, tx, model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: goPR, Head: head,
		Reason: reason, Summary: "waits for your go"})
}

func recordVerdict(ctx context.Context, tx *store.Tx, v model.GateVerdict) error {
	detail, attrs, err := v.Record()
	if err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: proj, TaskID: taskID, Detail: detail,
		Attrs: attrs})
	return err
}

// verdict records v as the latest verdict of t1.
func (e *env) verdict(t *testing.T, v model.GateVerdict) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return recordVerdict(ctx, tx, v)
	}); err != nil {
		t.Fatal(err)
	}
}

// gatingAt moves t1 to gating with a ready verdict for head and reason.
func (e *env) gatingAt(t *testing.T, head string, reason model.GateReason) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, taskID, model.TaskGating, ""); err != nil {
			return err
		}
		return verdictAt(ctx, tx, head, reason)
	}); err != nil {
		t.Fatal(err)
	}
}

// pushed records that the scheduler now gates head of t1.
func (e *env) pushed(t *testing.T, head string) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLoopState(ctx, store.LoopState{TaskID: taskID, GatedHead: head})
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) goOn(t *testing.T) model.Confirmation {
	t.Helper()
	c, err := e.svc.RequestGo(context.Background(), taskID, apiAsk)
	if err != nil {
		t.Fatalf("RequestGo: %v", err)
	}
	return c
}

func (e *env) confirmationIn(t *testing.T, status model.ConfirmStatus, id string) bool {
	t.Helper()
	cs, err := e.svc.Confirmations(context.Background(), status)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.ID == id {
			return true
		}
	}
	return false
}

// see SCENARIOS OA-106
func TestOA106GoBindsToTheHead(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-106_the_confirmation_stores_the_pr_and_the_full_head", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		c := e.goOn(t)
		if c.PR != goPR || c.Head != fullHeadA {
			t.Errorf("confirmation PR %d head %q, want %d %q", c.PR, c.Head, goPR, fullHeadA)
		}
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if got := e.goHeads(t); len(got) != 1 || got[0] != fullHeadA {
			t.Errorf("owner_go heads = %v, want one bound to %s", got, fullHeadA)
		}
	})
	t.Run("OA-106_a_push_between_request_and_confirm_refuses_and_spends_it", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		c := e.goOn(t)
		e.pushed(t, fullHeadB)
		err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken)
		if !errors.Is(err, ErrHeadMoved) {
			t.Fatalf("Approve after a push = %v, want ErrHeadMoved", err)
		}
		for _, h := range []string{model.ShortHead(fullHeadA), model.ShortHead(fullHeadB)} {
			if !strings.Contains(err.Error(), h) {
				t.Errorf("refusal %q does not name %s", err, h)
			}
		}
		if !e.confirmationIn(t, model.ConfirmDenied, c.ID) {
			t.Errorf("%s is not denied after the refusal", c.ID)
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads = %v, want none", got)
		}
		if got := e.state(t); got != model.TaskGating {
			t.Errorf("task state = %s, want gating", got)
		}
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmBySession); !errors.Is(err, ErrConfirmClosed) {
			t.Errorf("a second approve = %v, want ErrConfirmClosed", err)
		}
	})
	t.Run("OA-106_a_head_that_cannot_be_read_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		c := e.goOn(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return verdictAt(ctx, tx, "", "")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, ErrHeadUnknown) {
			t.Fatalf("Approve without a readable head = %v, want ErrHeadUnknown", err)
		}
		if !e.confirmationIn(t, model.ConfirmDenied, c.ID) {
			t.Errorf("%s is not denied after the refusal", c.ID)
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads = %v, want none", got)
		}
	})
	t.Run("OA-106_a_go_for_a_pr_that_was_replaced_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		c := e.goOn(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			v := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: goPR + 1, Head: fullHeadA}
			detail, attrs, err := v.Record()
			if err != nil {
				return err
			}
			_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: proj, TaskID: taskID,
				Detail: detail, Attrs: attrs})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, ErrHeadMoved) {
			t.Fatalf("Approve for a replaced PR = %v, want ErrHeadMoved", err)
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads = %v, want none", got)
		}
	})
	t.Run("OA-106_a_request_without_a_known_head_stores_nothing", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, taskID, model.TaskGating, "")
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.RequestGo(ctx, taskID, apiAsk); !errors.Is(err, ErrHeadUnknown) {
			t.Fatalf("RequestGo without a verdict = %v, want ErrHeadUnknown", err)
		}
		if got, err := e.svc.Confirmations(ctx, model.ConfirmPending); err != nil || len(got) != 0 {
			t.Errorf("pending = %+v %v, want none", got, err)
		}
	})
	t.Run("OA-106_a_request_while_the_gate_reads_a_newer_head_stores_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		e.pushed(t, fullHeadB)
		_, err := e.svc.RequestGo(ctx, taskID, apiAsk)
		if !errors.Is(err, ErrHeadUnknown) || !errors.Is(err, ErrNotReady) ||
			!strings.Contains(err.Error(), model.ShortHead(fullHeadA)) || !strings.Contains(err.Error(), model.ShortHead(fullHeadB)) {
			t.Fatalf("RequestGo = %v, want ErrHeadUnknown naming both heads", err)
		}
		if got, err := e.svc.Confirmations(ctx, model.ConfirmPending); err != nil || len(got) != 0 {
			t.Errorf("pending = %+v %v, want none", got, err)
		}
		e.verdict(t, model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: goPR, Head: fullHeadB})
		if c := e.goOn(t); c.Head != fullHeadB {
			t.Errorf("head after the new verdict = %q, want %s", c.Head, fullHeadB)
		}
	})
	t.Run("OA-106_a_go_for_a_new_head_is_a_new_confirmation", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		first := e.goOn(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return verdictAt(ctx, tx, fullHeadB, "")
		}); err != nil {
			t.Fatal(err)
		}
		second := e.goOn(t)
		if second.ID == first.ID || second.Head != fullHeadB {
			t.Errorf("second request = %s head %q, want a new confirmation for %s", second.ID, second.Head, fullHeadB)
		}
	})
}

// see SCENARIOS OA-107
func TestOA107OwnerPathGoNeedsTheSession(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-107_the_confirm_token_is_refused_and_the_session_accepted_on_the_same_head", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, model.ReasonGuardedPath)
		c := e.goOn(t)
		err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken)
		if !errors.Is(err, ErrConfirmSession) || !strings.Contains(err.Error(), "session") {
			t.Fatalf("Approve by the token = %v, want ErrConfirmSession naming the session", err)
		}
		if !e.confirmationIn(t, model.ConfirmPending, c.ID) {
			t.Fatalf("%s is not pending after the token was refused", c.ID)
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads after the token = %v, want none", got)
		}
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmBySession); err != nil {
			t.Fatalf("Approve by the session: %v", err)
		}
		if got := e.goHeads(t); len(got) != 1 || got[0] != fullHeadA {
			t.Errorf("owner_go heads = %v, want one bound to %s", got, fullHeadA)
		}
	})
	t.Run("OA-107_a_head_the_gate_has_not_judged_ready_needs_the_session_or_the_ready_verdict", func(t *testing.T) {
		for name, release := range map[string]func(*env, *testing.T) model.ConfirmBy{
			"session": func(*env, *testing.T) model.ConfirmBy { return model.ConfirmBySession },
			"token_after_the_ready_verdict": func(e *env, t *testing.T) model.ConfirmBy {
				e.verdict(t, model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: goPR, Head: fullHeadA})
				return model.ConfirmByToken
			},
		} {
			t.Run(name, func(t *testing.T) {
				e := newEnv(t)
				e.gatingAt(t, fullHeadA, "")
				e.verdict(t, model.GateVerdict{State: model.VerdictRed, PR: goPR, Head: fullHeadA, Reason: model.ReasonCIRed})
				c := e.goOn(t)
				if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, ErrConfirmSession) {
					t.Fatalf("Approve by the token = %v, want ErrConfirmSession", err)
				}
				if !e.confirmationIn(t, model.ConfirmPending, c.ID) || len(e.goHeads(t)) != 0 {
					t.Fatalf("after the token: owner_go %v; want %s pending and no go", e.goHeads(t), c.ID)
				}
				if err := e.svc.Approve(ctx, c.ID, release(e, t)); err != nil {
					t.Fatalf("Approve: %v", err)
				}
				if got := e.goHeads(t); len(got) != 1 || got[0] != fullHeadA {
					t.Errorf("owner_go heads = %v, want one bound to %s", got, fullHeadA)
				}
			})
		}
	})
	t.Run("OA-107_a_ready_verdict_from_before_a_resume_does_not_release_the_token", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, "")
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, taskID, model.TaskNeedsOwner, "stuck")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.ResumeTask(ctx, taskID, ""); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, taskID, model.TaskGating, "")
		}); err != nil {
			t.Fatal(err)
		}
		c := e.goOn(t)
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, ErrConfirmSession) {
			t.Fatalf("Approve by the token = %v, want ErrConfirmSession", err)
		}
		if !e.confirmationIn(t, model.ConfirmPending, c.ID) || len(e.goHeads(t)) != 0 {
			t.Fatalf("after the token: owner_go %v; want %s pending and no go", e.goHeads(t), c.ID)
		}
		e.verdict(t, model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: goPR, Head: fullHeadA})
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); err != nil {
			t.Errorf("Approve by the token after the new ready verdict: %v", err)
		}
	})
	t.Run("OA-107_a_push_to_an_owner_path_pr_spends_the_confirmation_by_the_token_too", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, model.ReasonGuardedPath)
		c := e.goOn(t)
		e.pushed(t, fullHeadB)
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, ErrHeadMoved) {
			t.Fatalf("Approve after a push = %v, want ErrHeadMoved", err)
		}
		if !e.confirmationIn(t, model.ConfirmDenied, c.ID) {
			t.Errorf("%s is not denied after the push", c.ID)
		}
	})
	t.Run("OA-107_a_cancel_of_an_owner_path_task_stays_confirmable_by_the_token", func(t *testing.T) {
		e := newEnv(t)
		e.gatingAt(t, fullHeadA, model.ReasonGuardedPath)
		c, err := e.svc.RequestCancel(ctx, taskID, "", "", false, apiAsk)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); err != nil {
			t.Fatalf("Approve of the cancel by the token: %v", err)
		}
		if got := e.state(t); got != model.TaskCanceled {
			t.Errorf("task state = %s, want canceled", got)
		}
	})
}

// see SCENARIOS OA-108
func TestOA108ConfirmAndEffectAreOneWrite(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	var failing atomic.Bool
	st := storetest.OpenFile(t, storetest.Path(t), clk, func(int, string) error {
		if failing.Load() {
			return errDiskGone
		}
		return nil
	})
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "bind the go", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskGating, ""); err != nil {
			return err
		}
		return verdictAt(ctx, tx, fullHeadA, "")
	}); err != nil {
		t.Fatal(err)
	}
	e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil), clk: clk}
	c := e.goOn(t)
	failing.Store(true)
	if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, errDiskGone) {
		t.Fatalf("Approve with a failing write = %v, want errDiskGone", err)
	}
	failing.Store(false)
	if !e.confirmationIn(t, model.ConfirmPending, c.ID) || len(e.goHeads(t)) != 0 {
		t.Fatalf("after the failed write: pending %v, owner_go %v; want pending and no go",
			e.confirmationIn(t, model.ConfirmPending, c.ID), e.goHeads(t))
	}
	if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); err != nil {
		t.Fatalf("Approve again: %v", err)
	}
	if err := e.svc.Approve(ctx, c.ID, model.ConfirmByToken); !errors.Is(err, ErrConfirmClosed) {
		t.Errorf("a second confirm of %s = %v, want ErrConfirmClosed", c.ID, err)
	}
	if got := e.goHeads(t); len(got) != 1 {
		t.Errorf("owner_go heads = %v, want exactly one", got)
	}
}
