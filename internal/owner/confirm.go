package owner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Errors of the confirmation of a go or cancel; the API maps them to 409.
var (
	// ErrConfirmClosed is an approve or deny of a confirmation that is not pending any more.
	ErrConfirmClosed = errors.New("owner: confirmation is closed")
	// ErrConfirmExpired is an approve or deny after the confirmation's expiry; it closes as expired.
	ErrConfirmExpired = errors.New("owner: confirmation expired")
	// ErrHeadUnknown is a go whose PR head fanind cannot read from the store; it also wraps ErrNotReady.
	ErrHeadUnknown = errors.New("owner: PR head unknown")
	// ErrConfirmSession is a go the bare confirm token cannot approve; the API maps it to 403.
	ErrConfirmSession = errors.New("owner: the go needs the confirm session")
)

// The reasons a confirmation closes with.
const (
	closedApproved = "approved"
	closedDenied   = "denied"
	closedExpired  = "expired before the approval"
	closedStale    = "the task changed before the approval: "
)

// RequestGo validates a go on id as Go does and stores a pending confirmation of it, bound to the PR and head
// fanind knows now; the task stays as it is until Approve (SCENARIOS OA-68, OA-106). ask is stored with it and grants
// nothing (SCENARIOS UT-3).
func (s *Service) RequestGo(ctx context.Context, id model.TaskID, ask model.ConfirmAsk) (model.Confirmation, error) {
	var c model.Confirmation
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := checkGo(ctx, tx, id); err != nil {
			return err
		}
		cur, err := tx.CurrentPR(ctx, id)
		if err != nil {
			return err
		}
		head := cmp.Or(cur.Gated, cur.Verdict)
		if cur.PR < 1 || head == "" {
			return fmt.Errorf("%w (%w): task %q has no gated PR head yet; wait for its gate verdict, then ask for the go",
				ErrHeadUnknown, ErrNotReady, id)
		}
		if cur.Verdict != "" && cur.Verdict != head {
			return fmt.Errorf("%w (%w): the gate reads head %s of task %q, its latest verdict is for %s; wait for the new "+
				"verdict, then ask for the go", ErrHeadUnknown, ErrNotReady, model.ShortHead(head), id, model.ShortHead(cur.Verdict))
		}
		c, err = tx.AddConfirmation(ctx, model.Confirmation{Action: model.ConfirmGo, Task: id, PR: cur.PR, Head: head,
			RequestedBy: ask.Origin, ApprovesNow: ask.ApprovesNow})
		return err
	})
	if err != nil {
		return model.Confirmation{}, fmt.Errorf("owner: confirm go on task %q: %w", id, err)
	}
	return c, nil
}

// RequestCancel validates a cancel of id as CancelWith does and stores a pending confirmation of it (SCENARIOS OA-68).
func (s *Service) RequestCancel(ctx context.Context, id, replacement model.TaskID, reason string, cascade bool,
	ask model.ConfirmAsk) (model.Confirmation, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = DefaultCancelReason
	}
	replacement = model.TaskID(strings.TrimSpace(string(replacement)))
	var c model.Confirmation
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, _, err := checkCancel(ctx, tx, id, replacement, cascade); err != nil {
			return err
		}
		var err error
		c, err = tx.AddConfirmation(ctx, model.Confirmation{Action: model.ConfirmCancel, Task: id, Reason: reason,
			Replacement: replacement, Cascade: cascade, RequestedBy: ask.Origin, ApprovesNow: ask.ApprovesNow})
		return err
	})
	if err != nil {
		return model.Confirmation{}, fmt.Errorf("owner: confirm cancel of task %q: %w", id, err)
	}
	return c, nil
}

// Confirmations lists the confirmations in status, newest first.
func (s *Service) Confirmations(ctx context.Context, status model.ConfirmStatus) ([]model.Confirmation, error) {
	return s.store.Confirmations(ctx, status)
}

// Approve applies a pending confirmation in one transaction: it checks the task again and then runs the go or the
// cancel. A task that changed, or a go whose PR head moved or cannot be read, closes the confirmation and returns
// the refusal; an expired or closed confirmation applies nothing. A go that needs the confirm session,
// approved by the bare token, is refused and stays pending (SCENARIOS OA-68, OA-70, OA-71, OA-72, OA-106, OA-107, OA-108).
func (s *Service) Approve(ctx context.Context, id string, by model.ConfirmBy) error {
	var (
		asked   []askedQuestion
		refusal error
	)
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		c, done, err := openConfirmation(ctx, tx, id, &refusal)
		if err != nil || done {
			return err
		}
		var check error
		switch c.Action {
		case model.ConfirmGo:
			var held error
			if check, held, err = checkGoConfirm(ctx, tx, c, by); err != nil || held != nil {
				refusal = held
				return err
			}
		default:
			_, _, check = checkCancel(ctx, tx, c.Task, c.Replacement, c.Cascade)
		}
		if check != nil {
			refusal = check
			return tx.CloseConfirmation(ctx, id, model.ConfirmDenied, closedStale+check.Error())
		}
		if err := tx.CloseConfirmation(ctx, id, model.ConfirmApproved, closedApproved); err != nil {
			return err
		}
		if c.Action == model.ConfirmGo {
			return goHeadTx(ctx, tx, c.Task, c.Head)
		}
		asked, err = cancelWithTx(ctx, tx, c.Task, c.Replacement, c.Reason, c.Cascade)
		return err
	})
	if err != nil {
		return fmt.Errorf("owner: approve %s: %w", id, err)
	}
	if refusal != nil {
		return fmt.Errorf("owner: approve %s: %w", id, refusal)
	}
	s.notifyAll(ctx, asked)
	return nil
}

// checkGoConfirm checks go confirmation c in tx: check refuses it and closes it (a moved or unknown head, a task out
// of gating), held refuses it and keeps it pending (a go that needs the confirm session).
func checkGoConfirm(ctx context.Context, tx *store.Tx, c model.Confirmation, by model.ConfirmBy) (check, held, err error) {
	cur, err := tx.CurrentPR(ctx, c.Task)
	if err != nil {
		return nil, nil, err
	}
	if check = headRefusal(c, cur); check != nil {
		return check, nil, nil
	}
	if _, check = checkGo(ctx, tx, c.Task); check != nil {
		return check, nil, nil
	}
	if by == model.ConfirmBySession {
		return nil, nil, nil
	}
	return nil, tokenRefusal(c, cur), nil
}

// tokenRefusal refuses the bare confirm token for go confirmation c when its head needs the confirm session.
func tokenRefusal(c model.Confirmation, cur store.CurrentPR) error {
	why := sessionReason(cur, c.Head)
	if why == "" {
		return nil
	}
	return fmt.Errorf("%w: %s; the confirm token alone does not release it, approve %s from the confirm page of the web UI "+
		"in a signed-in confirm session; it stays pending", ErrConfirmSession, why, c.ID)
}

// sessionReason says why a go for head needs the confirm session, "" when it does not: the head changes owner paths,
// or its latest verdict is not ready, so the gate may still find some (SCENARIOS OA-107).
func sessionReason(cur store.CurrentPR, head string) string {
	switch {
	case cur.Reason == model.ReasonGuardedPath:
		return fmt.Sprintf("PR #%d at %s changes owner paths", cur.PR, model.ShortHead(head))
	case !cur.Ready || head == "" || cur.Verdict != head:
		return fmt.Sprintf("the PR of the task at %s has no verdict that is ready for the go yet", model.ShortHead(head))
	}
	return ""
}

// headRefusal refuses go confirmation c when the PR fanind knows now, cur, is not the PR and head c was asked for.
func headRefusal(c model.Confirmation, cur store.CurrentPR) error {
	if c.Head == "" || (cur.Gated == "" && cur.Verdict == "") {
		return fmt.Errorf("%w (%w): the PR head of task %q cannot be read; nothing was applied, ask for a new go once "+
			"the gate read the PR", ErrHeadUnknown, ErrNotReady, c.Task)
	}
	for _, now := range []string{cur.Gated, cur.Verdict} {
		if now != "" && now != c.Head {
			return fmt.Errorf("%w (%w): the go was asked for head %s, the PR is now at %s; nothing was applied, ask "+
				"for a new go on the new head", ErrHeadMoved, ErrNotReady, model.ShortHead(c.Head), model.ShortHead(now))
		}
	}
	if cur.PR != 0 && cur.PR != c.PR {
		return fmt.Errorf("%w (%w): the go was asked for PR #%d, the task's PR is now #%d; nothing was applied, ask "+
			"for a new go", ErrHeadMoved, ErrNotReady, c.PR, cur.PR)
	}
	return nil
}

// Deny closes a pending confirmation without applying it (SCENARIOS OA-68).
func (s *Service) Deny(ctx context.Context, id string) error {
	var refusal error
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, done, err := openConfirmation(ctx, tx, id, &refusal)
		if err != nil || done {
			return err
		}
		return tx.CloseConfirmation(ctx, id, model.ConfirmDenied, closedDenied)
	})
	if err != nil {
		return fmt.Errorf("owner: deny %s: %w", id, err)
	}
	if refusal != nil {
		return fmt.Errorf("owner: deny %s: %w", id, refusal)
	}
	return nil
}

// openConfirmation reads confirmation id for an approve or deny. A confirmation that is closed or expired sets
// *refusal (an expired one is closed as such, committed by the caller) and answers done.
func openConfirmation(ctx context.Context, tx *store.Tx, id string, refusal *error) (model.Confirmation, bool, error) {
	c, err := tx.Confirmation(ctx, id)
	if err != nil {
		return model.Confirmation{}, false, err
	}
	if c.Status != model.ConfirmPending {
		*refusal = fmt.Errorf("%w: %s is %s; nothing was applied, ask for a new go or cancel", ErrConfirmClosed, id, c.Status)
		return c, true, nil
	}
	if !tx.Now().Before(c.ExpiresAt) {
		*refusal = fmt.Errorf("%w: %s expired at %s; nothing was applied, ask for a new go or cancel", ErrConfirmExpired, id,
			c.ExpiresAt.UTC().Format("15:04:05"))
		return c, true, tx.CloseConfirmation(ctx, id, model.ConfirmExpired, closedExpired)
	}
	return c, false, nil
}
