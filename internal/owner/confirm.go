package owner

import (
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
)

// The reasons a confirmation closes with.
const (
	closedApproved = "approved"
	closedDenied   = "denied"
	closedExpired  = "expired before the approval"
	closedStale    = "the task changed before the approval: "
)

// RequestGo validates a go on id as Go does and stores a pending confirmation of it; the task stays as it is until
// Approve (SCENARIOS OA-68). ask is stored with it and grants nothing (SCENARIOS UT-3).
func (s *Service) RequestGo(ctx context.Context, id model.TaskID, ask model.ConfirmAsk) (model.Confirmation, error) {
	var c model.Confirmation
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := checkGo(ctx, tx, id); err != nil {
			return err
		}
		var err error
		c, err = tx.AddConfirmation(ctx, model.Confirmation{Action: model.ConfirmGo, Task: id,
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
// cancel. A task that changed closes the confirmation and returns the go's or cancel's own error; an expired or
// closed confirmation applies nothing (SCENARIOS OA-68, OA-70, OA-71, OA-72).
func (s *Service) Approve(ctx context.Context, id string) error {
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
			if _, check = checkGo(ctx, tx, c.Task); check == nil {
				check = goSentBack(ctx, tx, c)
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
			return goTx(ctx, tx, c.Task)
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

// goSentBack refuses go confirmation c once the owner sent its task's PR back after c was asked, whatever head waits
// now (SCENARIOS MG-52).
func goSentBack(ctx context.Context, tx *store.Tx, c model.Confirmation) error {
	back, err := sentBackSince(ctx, tx, c.Task, c.RequestedAt)
	if err != nil || !back {
		return err
	}
	return fmt.Errorf("%w: the owner sent the PR of task %q back after this go was asked; fanin asks for the go of "+
		"the new head when it is green", ErrNotReady, c.Task)
}
