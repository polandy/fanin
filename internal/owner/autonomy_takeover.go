package owner

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// keyAutoAnswerTakenOver marks in owner_settings, under the global scope, that the take-over ran.
const keyAutoAnswerTakenOver = "auto_answer_taken_over"

const (
	takenOverDetail = "%s: policy %s -> %s (taken over from auto_answer)"
	rejectedDetail  = "project %s: auto_answer %v is not true or false, so no auto_answer entry was taken over; " +
		"set the policy in fanin ('fanin autonomy set --project %s --policy %s|%s') or correct the key, then restart fanind"
)

// AutoAnswerEntry is a project's auto_answer as its config writes it.
type AutoAnswerEntry struct {
	Project string
	Value   any
}

// TakeOverAutoAnswer stores each entry as the project's policy, once per installation: false is ask, true is
// autopilot. A project with a stored policy keeps it, and true does not override a global ask. One invalid value
// writes no row and no mark, logs auto_answer_rejected and returns ErrInvalidSetting (SCENARIOS AU-22).
func (s *Service) TakeOverAutoAnswer(ctx context.Context, entries []AutoAnswerEntry) error {
	var rejected model.Event
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, done, err := tx.OwnerSetting(ctx, store.OwnerScopeGlobal, keyAutoAnswerTakenOver)
		if err != nil || done {
			return err
		}
		policies, bad, err := takenPolicies(ctx, tx, entries)
		if err != nil {
			return err
		}
		if bad != nil {
			rejected = model.Event{Type: model.EventAutoAnswerRejected, Project: bad.Project,
				Detail: fmt.Sprintf(rejectedDetail, bad.Project, bad.Value, bad.Project, PolicyAutopilot, PolicyAsk)}
			_, err := tx.AppendEvent(ctx, rejected)
			return err
		}
		for _, e := range entries {
			if err := takeOver(ctx, tx, e.Project, policies[e.Project]); err != nil {
				return err
			}
		}
		return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: store.OwnerScopeGlobal, Key: keyAutoAnswerTakenOver,
			Value: "true"})
	})
	if err != nil {
		return fmt.Errorf("owner: take over auto_answer: %w", err)
	}
	if rejected.Detail != "" {
		return fmt.Errorf("%w: %s", ErrInvalidSetting, rejected.Detail)
	}
	return nil
}

// takenPolicies is the policy each entry stands for, a project with a stored one left out; bad is the first entry
// that is neither true nor false.
func takenPolicies(ctx context.Context, tx *store.Tx, entries []AutoAnswerEntry) (map[string]Policy, *AutoAnswerEntry,
	error) {
	policies := map[string]Policy{}
	for _, e := range entries {
		_, own, err := tx.OwnerSetting(ctx, e.Project, keyPolicy)
		if err != nil {
			return nil, nil, err
		}
		if own {
			continue
		}
		on, ok := e.Value.(bool)
		if !ok {
			return nil, &e, nil
		}
		policies[e.Project] = PolicyAsk
		if on {
			policies[e.Project] = PolicyAutopilot
		}
	}
	return policies, nil, nil
}

// takeOver stores one project's policy; the empty policy is none to store.
func takeOver(ctx context.Context, tx *store.Tx, project string, policy Policy) error {
	if policy == "" {
		return nil
	}
	// Only the policy rows are read: another setting that does not parse must not stop the start. The project has no
	// row of its own here, so the global one or the built-in holds.
	before := string(BuiltinAutonomy().Policy)
	global, ok, err := tx.OwnerSetting(ctx, store.OwnerScopeGlobal, keyPolicy)
	if err != nil {
		return err
	}
	if ok {
		before = global.Value
		if parsePolicy(&Autonomy{}, before) != nil {
			before = unreadableValue
		}
	}
	// Autopilot is written over nothing but autopilot: a global ask is the owner's word, an unreadable one gets no guess.
	if policy == PolicyAutopilot && before != string(PolicyAutopilot) {
		return nil
	}
	if err := tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: project, Key: keyPolicy, Value: string(policy)}); err != nil {
		return err
	}
	scope := project
	if scope == store.OwnerScopeGlobal {
		project = ""
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventAutonomySet, Project: project,
		Detail: fmt.Sprintf(takenOverDetail, scope, before, policy)})
	return err
}

// PolicyInEffect is the policy the scheduler answers by. unclaimedAsk says the project still writes an auto_answer
// that is not true: without a stored policy of its own that is ask, taken over or not (SCENARIOS AU-22, AU-25).
func (s *Service) PolicyInEffect(ctx context.Context, project string, unclaimedAsk bool) (Policy, error) {
	look, err := s.snapshot(ctx)
	if err != nil {
		return "", err
	}
	a, _, err := resolve(look, project)
	if err != nil || !unclaimedAsk {
		return a.Policy, err
	}
	_, own, err := look(project, keyPolicy)
	if err != nil {
		return "", fmt.Errorf("%w: scope %q key %q: %w", ErrUnreadableSetting, project, keyPolicy, err)
	}
	if own {
		return a.Policy, nil
	}
	return PolicyAsk, nil
}

// EntryHasNoEffect says whether project's auto_answer of value can be deleted: the take-over ran, and the value is
// true or the project has a stored policy of its own (SCENARIOS AU-22).
func (s *Service) EntryHasNoEffect(ctx context.Context, project string, value any) (bool, error) {
	look, err := s.snapshot(ctx)
	if err != nil {
		return false, err
	}
	_, done, err := look(store.OwnerScopeGlobal, keyAutoAnswerTakenOver)
	if err != nil {
		return false, fmt.Errorf("%w: key %q: %w", ErrUnreadableSetting, keyAutoAnswerTakenOver, err)
	}
	_, own, err := look(project, keyPolicy)
	if err != nil {
		return false, fmt.Errorf("%w: scope %q key %q: %w", ErrUnreadableSetting, project, keyPolicy, err)
	}
	return done && (value == true || own), nil
}
