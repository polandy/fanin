package report

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS RP-61: while a drain repeat of the run is stored, a blocked report for the drain (env_broken,
// verify_red_outside_diff) is refused and records nothing; one that needs the owner and any other kind pass, and
// after the repeat is gone the blocked report passes.
func TestRP61BlockedWhileARepeatIsStored(t *testing.T) {
	ctx := context.Background()
	blocked := func(reason model.BlockedReason) model.Result {
		res := model.Result{Kind: model.ResultBlocked, Reason: reason, Text: "fanind is draining"}
		if reason == model.ReasonVerifyRedOutsideDiff {
			res.Test = "a_test.go"
		}
		return res
	}
	put := func(t *testing.T, e *env) {
		t.Helper()
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.PutRepeat(ctx, store.Repeat{RunID: "r2", Kind: store.RepeatPush, Head: "abc"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, reason := range []model.BlockedReason{model.ReasonEnvBroken, model.ReasonVerifyRedOutsideDiff} {
		t.Run("refused_"+string(reason), func(t *testing.T) {
			e := newEnv(t)
			put(t, e)
			if err := e.svc.Report(ctx, "r2", curToken, blocked(reason)); !errors.Is(err, ErrRepeatPending) {
				t.Fatalf("Report = %v, want ErrRepeatPending", err)
			}
			if run, err := e.st.Run(ctx, "r2"); err != nil || run.Result != nil {
				t.Errorf("run r2 = %+v, %v; want no result recorded", run.Result, err)
			}
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.DropRepeat(ctx, "r2", store.RepeatPush)
			}); err != nil {
				t.Fatal(err)
			}
			if err := e.svc.Report(ctx, "r2", curToken, blocked(reason)); err != nil {
				t.Errorf("Report after the repeat is gone = %v, want it recorded", err)
			}
		})
	}
	t.Run("needs_secret_passes", func(t *testing.T) {
		e := newEnv(t)
		put(t, e)
		if err := e.svc.Report(ctx, "r2", curToken, blocked(model.ReasonNeedsSecret)); err != nil {
			t.Errorf("Report = %v, want needs_secret recorded", err)
		}
	})
	t.Run("a_wrong_token_is_still_the_token_refusal", func(t *testing.T) {
		e := newEnv(t)
		put(t, e)
		if err := e.svc.Report(ctx, "r2", "nope", blocked(model.ReasonEnvBroken)); !errors.Is(err, ErrToken) {
			t.Errorf("Report = %v, want ErrToken", err)
		}
	})
}
