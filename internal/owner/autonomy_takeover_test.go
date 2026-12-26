package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	otherProj = "beta"
	notABool  = "sometimes"
)

func (e *env) takeOver(t *testing.T, entries ...AutoAnswerEntry) error {
	t.Helper()
	return e.svc.TakeOverAutoAnswer(context.Background(), entries)
}

func (e *env) marked(t *testing.T) bool {
	t.Helper()
	_, ok, err := e.st.OwnerSetting(context.Background(), store.OwnerScopeGlobal, keyAutoAnswerTakenOver)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func (e *env) policy(t *testing.T, project string) (Policy, bool) {
	t.Helper()
	a, own := e.autonomy(t, project)
	return a.Policy, own
}

func TestTakeOverAutoAnswer(t *testing.T) {
	t.Run("AU-22_false_is_taken_over_as_ask_and_true_as_autopilot", func(t *testing.T) {
		e := newEnv(t)
		if err := e.takeOver(t, AutoAnswerEntry{proj, false}, AutoAnswerEntry{otherProj, true}); err != nil {
			t.Fatal(err)
		}
		for project, want := range map[string]Policy{proj: PolicyAsk, otherProj: PolicyAutopilot} {
			if got, own := e.policy(t, project); got != want || !own {
				t.Errorf("%s = %s (own %v), want its own %s", project, got, own, want)
			}
		}
		if !e.marked(t) {
			t.Error("no mark stored")
		}
		want := []string{
			proj + ": policy autopilot -> ask (taken over from auto_answer)",
			otherProj + ": policy autopilot -> autopilot (taken over from auto_answer)",
		}
		if d := cmp.Diff(want, e.events(t, model.EventAutonomySet)); d != "" {
			t.Errorf("events (-want +got):\n%s", d)
		}
	})
	t.Run("AU-22_an_invalid_value_writes_no_row_and_no_mark_and_is_reported", func(t *testing.T) {
		e := newEnv(t)
		err := e.takeOver(t, AutoAnswerEntry{proj, false}, AutoAnswerEntry{otherProj, notABool})
		if !errors.Is(err, ErrInvalidSetting) {
			t.Fatalf("TakeOverAutoAnswer = %v, want ErrInvalidSetting", err)
		}
		want := "project beta: auto_answer sometimes is not true or false, so no auto_answer entry was taken over; " +
			"set the policy in fanin ('fanin autonomy set --project beta --policy autopilot|ask') " +
			"or correct the key, then restart fanind"
		if d := cmp.Diff([]string{want}, e.events(t, model.EventAutoAnswerRejected)); d != "" {
			t.Errorf("events (-want +got):\n%s", d)
		}
		if _, own := e.policy(t, proj); own || e.marked(t) {
			t.Errorf("own row %v, mark %v; want neither", own, e.marked(t))
		}
		if got := e.events(t, model.EventAutonomySet); len(got) != 0 {
			t.Errorf("autonomy_set = %q, want none", got)
		}
	})
	t.Run("AU-22_a_second_start_takes_nothing", func(t *testing.T) {
		e := newEnv(t)
		if err := e.takeOver(t); err != nil {
			t.Fatal(err)
		}
		if err := e.takeOver(t, AutoAnswerEntry{proj, false}, AutoAnswerEntry{otherProj, notABool}); err != nil {
			t.Fatal(err)
		}
		if _, own := e.policy(t, proj); own {
			t.Error("a second start wrote a row")
		}
		if got := e.events(t, model.EventAutoAnswerRejected); len(got) != 0 {
			t.Errorf("a second start reported %q", got)
		}
	})
	t.Run("AU-22_a_stored_policy_of_the_project_stays_and_its_value_is_not_checked", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, proj, AutonomyChange{Policy: ptr(PolicyAsk)})
		if err := e.takeOver(t, AutoAnswerEntry{proj, notABool}); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.policy(t, proj); got != PolicyAsk || !e.marked(t) {
			t.Errorf("policy %s, mark %v; want ask and a mark", got, e.marked(t))
		}
	})
	t.Run("AU-22_true_is_not_written_over_a_global_ask", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, store.OwnerScopeGlobal, AutonomyChange{Policy: ptr(PolicyAsk)})
		if err := e.takeOver(t, AutoAnswerEntry{proj, true}); err != nil {
			t.Fatal(err)
		}
		if got, own := e.policy(t, proj); got != PolicyAsk || own {
			t.Errorf("policy %s (own %v), want the global ask", got, own)
		}
	})
	t.Run("AU-22_an_unreadable_stored_limit_does_not_stop_the_take_over", func(t *testing.T) {
		e := newEnv(t)
		e.corrupt(t, store.OwnerScopeGlobal, keyMergesPerRun, "x")
		if err := e.takeOver(t, AutoAnswerEntry{proj, false}, AutoAnswerEntry{otherProj, true}); err != nil {
			t.Fatal(err)
		}
		want := []string{
			proj + ": policy autopilot -> ask (taken over from auto_answer)",
			otherProj + ": policy autopilot -> autopilot (taken over from auto_answer)",
		}
		if d := cmp.Diff(want, e.events(t, model.EventAutonomySet)); d != "" || !e.marked(t) {
			t.Errorf("mark %v, events (-want +got):\n%s", e.marked(t), d)
		}
	})
	t.Run("AU-22_an_unreadable_global_policy_takes_over_false_and_writes_no_true", func(t *testing.T) {
		e := newEnv(t)
		e.corrupt(t, store.OwnerScopeGlobal, keyPolicy, "x")
		if err := e.takeOver(t, AutoAnswerEntry{proj, false}, AutoAnswerEntry{otherProj, true}); err != nil {
			t.Fatal(err)
		}
		want := []string{proj + ": policy unreadable -> ask (taken over from auto_answer)"}
		if d := cmp.Diff(want, e.events(t, model.EventAutonomySet)); d != "" || !e.marked(t) {
			t.Errorf("mark %v, events (-want +got):\n%s", e.marked(t), d)
		}
	})
	t.Run("AU-22_an_unreadable_mark_is_an_error", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		if err := e.takeOver(t, AutoAnswerEntry{proj, false}); err == nil || errors.Is(err, ErrInvalidSetting) {
			t.Errorf("TakeOverAutoAnswer on a closed store = %v, want the store's error", err)
		}
	})
}

func TestTakeOverAutoAnswerUnderDefaults(t *testing.T) {
	global := AutoAnswerEntry{store.OwnerScopeGlobal, false}
	t.Run("AU-22_false_under_defaults_is_taken_over_as_the_global_ask", func(t *testing.T) {
		e := newEnv(t)
		if err := e.takeOver(t, AutoAnswerEntry{proj, true}, global); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.policy(t, store.OwnerScopeGlobal); got != PolicyAsk {
			t.Errorf("global = %s, want ask", got)
		}
		if got, own := e.policy(t, proj); got != PolicyAutopilot || !own {
			t.Errorf("%s = %s (own %v), want its written true", proj, got, own)
		}
		if got, _ := e.policy(t, "added"); got != PolicyAsk {
			t.Errorf("an added project = %s, want ask", got)
		}
		want := []string{
			proj + ": policy autopilot -> autopilot (taken over from auto_answer)",
			"global: policy autopilot -> ask (taken over from auto_answer)",
		}
		if d := cmp.Diff(want, e.events(t, model.EventAutonomySet)); d != "" {
			t.Errorf("events (-want +got):\n%s", d)
		}
	})
	t.Run("AU-22_a_stored_global_policy_stays", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, store.OwnerScopeGlobal, AutonomyChange{Policy: ptr(PolicyAutopilot)})
		if err := e.takeOver(t, global); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.policy(t, store.OwnerScopeGlobal); got != PolicyAutopilot {
			t.Errorf("global = %s, want the owner's autopilot", got)
		}
	})
}

func TestEntryHasNoEffect(t *testing.T) {
	noEffect := func(t *testing.T, e *env, value any) bool {
		t.Helper()
		got, err := e.svc.EntryHasNoEffect(context.Background(), proj, value)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	t.Run("AU-22_before_the_mark_every_entry_counts", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, proj, AutonomyChange{Policy: ptr(PolicyAsk)})
		if noEffect(t, e, true) || noEffect(t, e, false) {
			t.Error("an entry has no effect before the take-over")
		}
	})
	t.Run("AU-22_after_it_a_false_entry_without_a_row_counts", func(t *testing.T) {
		e := newEnv(t)
		if err := e.takeOver(t); err != nil {
			t.Fatal(err)
		}
		if !noEffect(t, e, true) || noEffect(t, e, false) {
			t.Error("want true to have no effect and false to count")
		}
		e.set(t, proj, AutonomyChange{Policy: ptr(PolicyAsk)})
		if !noEffect(t, e, false) {
			t.Error("a false entry beside a stored policy counts, want no effect")
		}
	})
	t.Run("AU-22_an_unreadable_store_is_an_error", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.EntryHasNoEffect(context.Background(), proj, true); !errors.Is(err, ErrUnreadableSetting) {
			t.Errorf("EntryHasNoEffect = %v, want ErrUnreadableSetting", err)
		}
	})
}

func TestPolicyInEffect(t *testing.T) {
	ctx := context.Background()
	in := func(t *testing.T, e *env, unclaimedAsk bool) Policy {
		t.Helper()
		p, err := e.svc.PolicyInEffect(ctx, proj, unclaimedAsk)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Run("AU-22_an_entry_not_taken_over_asks_until_the_owner_or_the_take_over_says_otherwise", func(t *testing.T) {
		e := newEnv(t)
		if got := in(t, e, true); got != PolicyAsk {
			t.Errorf("before the take-over = %s, want ask", got)
		}
		e.set(t, proj, AutonomyChange{Policy: ptr(PolicyAutopilot)})
		if got := in(t, e, true); got != PolicyAutopilot {
			t.Errorf("with its own row = %s, want autopilot", got)
		}
	})
	t.Run("AU-22_after_the_take_over_a_project_it_did_not_see_still_asks", func(t *testing.T) {
		e := newEnv(t)
		if err := e.takeOver(t, AutoAnswerEntry{otherProj, false}); err != nil {
			t.Fatal(err)
		}
		// proj is one added, or renamed from beta, after the take-over: it has no row of its own.
		if got := in(t, e, true); got != PolicyAsk {
			t.Errorf("an entry that is not true = %s, want ask", got)
		}
		if got := in(t, e, false); got != PolicyAutopilot {
			t.Errorf("no entry = %s, want autopilot", got)
		}
	})
	t.Run("AU-25_an_unreadable_setting_is_an_error", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: store.OwnerScopeGlobal, Key: keyPolicy, Value: "x"})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.PolicyInEffect(ctx, proj, false); !errors.Is(err, ErrUnreadableSetting) {
			t.Errorf("PolicyInEffect = %v, want ErrUnreadableSetting", err)
		}
	})
}
