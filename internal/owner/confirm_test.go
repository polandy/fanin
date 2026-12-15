package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// gating moves task t1 to gating, where a go releases it.
func (e *env) gating(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, taskID, model.TaskGating, "")
	}); err != nil {
		t.Fatal(err)
	}
}

// requestGo asks for the confirmation of a go on t1.
func (e *env) requestGo(t *testing.T) model.Confirmation {
	t.Helper()
	c, err := e.svc.RequestGo(context.Background(), taskID)
	if err != nil {
		t.Fatalf("RequestGo: %v", err)
	}
	return c
}

// see SCENARIOS OA-64
func TestConfirmRequest(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-64_go_waits_for_the_approval_and_changes_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		if c.Action != model.ConfirmGo || c.Task != taskID || c.Status != model.ConfirmPending {
			t.Errorf("confirmation = %+v, want a pending go on %s", c, taskID)
		}
		if got := e.events(t, model.EventOwnerGo); len(got) != 0 {
			t.Errorf("owner_go events %v before the approval, want none", got)
		}
		if got := e.state(t); got != model.TaskGating {
			t.Errorf("task state = %s, want gating", got)
		}
		if got := e.events(t, model.EventConfirmationRequested); len(got) != 1 {
			t.Errorf("confirmation_requested events %v, want one", got)
		}
	})
	t.Run("OA-64_a_request_the_go_would_refuse_stores_nothing", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.RequestGo(ctx, taskID); !errors.Is(err, ErrNotReady) {
			t.Errorf("RequestGo on a running task = %v, want ErrNotReady", err)
		}
		if _, err := e.svc.RequestGo(ctx, unknown); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RequestGo on an unknown task = %v, want ErrNotFound", err)
		}
		if got, err := e.svc.Confirmations(ctx, model.ConfirmPending); err != nil || len(got) != 0 {
			t.Errorf("pending = %+v %v, want none", got, err)
		}
	})
	t.Run("OA-64_a_cancel_the_cancel_would_refuse_stores_nothing", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.RequestCancel(ctx, taskID, "missing", "why", false); !errors.Is(err, store.ErrNotFound) &&
			!errors.Is(err, ErrBadReplacement) {
			t.Errorf("RequestCancel with an unknown replacement = %v, want ErrBadReplacement", err)
		}
		if _, err := e.svc.RequestCancel(ctx, taskID, "other", "why", true); !errors.Is(err, ErrBadReplacement) {
			t.Errorf("RequestCancel with a replacement and a cascade = %v, want ErrBadReplacement", err)
		}
		if got, err := e.svc.Confirmations(ctx, model.ConfirmPending); err != nil || len(got) != 0 {
			t.Errorf("pending = %+v %v, want none", got, err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Errorf("task state = %s, want running", got)
		}
	})
}

// see SCENARIOS OA-64, OA-68
func TestConfirmApprove(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-64_approve_runs_the_go", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		if err := e.svc.Approve(ctx, c.ID); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if d := cmp.Diff([]string{goDetail}, e.events(t, model.EventOwnerGo)); d != "" {
			t.Errorf("owner_go events (-want +got):\n%s", d)
		}
		if got, _ := e.svc.Confirmations(ctx, model.ConfirmApproved); len(got) != 1 {
			t.Errorf("approved = %+v, want the row", got)
		}
	})
	t.Run("OA-64_approve_runs_the_cancel_with_its_reason", func(t *testing.T) {
		e := newEnv(t)
		c, err := e.svc.RequestCancel(ctx, taskID, "", "stale idea", false)
		if err != nil {
			t.Fatalf("RequestCancel: %v", err)
		}
		if got := e.state(t); got != model.TaskRunning {
			t.Fatalf("task state after the request = %s, want running", got)
		}
		if err := e.svc.Approve(ctx, c.ID); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		if got := e.state(t); got != model.TaskCanceled {
			t.Errorf("task state = %s, want canceled", got)
		}
		if d := cmp.Diff([]string{"stale idea"}, e.events(t, model.EventTaskCancelled)); d != "" {
			t.Errorf("task_cancelled events (-want +got):\n%s", d)
		}
	})
	t.Run("OA-68_a_second_approve_applies_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		if err := e.svc.Approve(ctx, c.ID); err != nil {
			t.Fatalf("first Approve: %v", err)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrConfirmClosed) {
			t.Errorf("second Approve = %v, want ErrConfirmClosed", err)
		}
		if got := e.events(t, model.EventOwnerGo); len(got) != 1 {
			t.Errorf("owner_go events %v, want exactly one", got)
		}
	})
	t.Run("OA-66_an_expired_confirmation_applies_nothing_and_closes", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		e.clk.Advance(model.ConfirmationTTL)
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrConfirmExpired) {
			t.Fatalf("Approve after the expiry = %v, want ErrConfirmExpired", err)
		}
		if got := e.events(t, model.EventOwnerGo); len(got) != 0 {
			t.Errorf("owner_go events %v, want none", got)
		}
		if got, _ := e.svc.Confirmations(ctx, model.ConfirmExpired); len(got) != 1 {
			t.Errorf("expired = %+v, want the row", got)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrConfirmClosed) {
			t.Errorf("Approve of the closed row = %v, want ErrConfirmClosed", err)
		}
	})
	t.Run("OA-67_a_task_that_changed_closes_the_confirmation_and_stays_as_it_is", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, taskID, model.TaskCanceled, "gone")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrNotReady) {
			t.Fatalf("Approve of a stale go = %v, want ErrNotReady", err)
		}
		if got := e.events(t, model.EventOwnerGo); len(got) != 0 {
			t.Errorf("owner_go events %v, want none", got)
		}
		if got, _ := e.svc.Confirmations(ctx, model.ConfirmDenied); len(got) != 1 {
			t.Errorf("closed rows = %+v, want the stale one closed", got)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrConfirmClosed) {
			t.Errorf("Approve again = %v, want ErrConfirmClosed", err)
		}
	})
	t.Run("OA-67_a_cancel_of_a_task_that_ended_is_refused", func(t *testing.T) {
		e := newEnv(t)
		c, err := e.svc.RequestCancel(ctx, taskID, "", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(ctx, taskID, "", "by hand"); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrNotCancellable) {
			t.Errorf("Approve = %v, want ErrNotCancellable", err)
		}
		if got := e.events(t, model.EventTaskCancelled); len(got) != 1 {
			t.Errorf("task_cancelled events %v, want only the hand cancel", got)
		}
	})
	t.Run("an_unknown_id_is_not_found", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Approve(ctx, "cf-9"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Approve = %v, want ErrNotFound", err)
		}
		if err := e.svc.Deny(ctx, "cf-9"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Deny = %v, want ErrNotFound", err)
		}
	})
}

// see SCENARIOS OA-64
func TestConfirmDeny(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-64_deny_closes_the_row_and_applies_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		if err := e.svc.Deny(ctx, c.ID); err != nil {
			t.Fatalf("Deny: %v", err)
		}
		if got := e.events(t, model.EventOwnerGo); len(got) != 0 {
			t.Errorf("owner_go events %v, want none", got)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrConfirmClosed) {
			t.Errorf("Approve after the deny = %v, want ErrConfirmClosed", err)
		}
		if err := e.svc.Deny(ctx, c.ID); !errors.Is(err, ErrConfirmClosed) {
			t.Errorf("Deny again = %v, want ErrConfirmClosed", err)
		}
	})
	t.Run("OA-66_deny_after_the_expiry_closes_it_as_expired", func(t *testing.T) {
		e := newEnv(t)
		e.gating(t)
		c := e.requestGo(t)
		e.clk.Advance(model.ConfirmationTTL)
		if err := e.svc.Deny(ctx, c.ID); !errors.Is(err, ErrConfirmExpired) {
			t.Errorf("Deny after the expiry = %v, want ErrConfirmExpired", err)
		}
	})
}
