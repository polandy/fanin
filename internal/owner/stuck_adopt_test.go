package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const adoptHead = "feat/new"

// adoptWait reports PR 42 and parks t1 on the question to adopt head.
func (e *env) adoptWait(t *testing.T, head string) {
	t.Helper()
	e.reportPR(t)
	err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateAttrs(ctx, taskID, model.TaskNeedsOwner, blockDetail,
			model.Attrs{model.AttrAdoptBranch: head, model.AttrAdoptPR: "42"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AskStuck(context.Background(), taskID, model.StopOther); err != nil {
		t.Fatal(err)
	}
}

func TestStuckAdopt(t *testing.T) {
	t.Run("GH-64_the_question_offers_adopt_close_and_cancel_without_retry_gate", func(t *testing.T) {
		e := newEnv(t)
		e.adoptWait(t, adoptHead)
		qs := e.openOf(t, taskID)
		if len(qs) != 1 {
			t.Fatalf("questions = %v, want one", qs)
		}
		want := []string{StuckAdoptPrefix + adoptHead, StuckClosePR, StuckCancel}
		if d := cmp.Diff(want, labelsOf(qs[0])); d != "" {
			t.Errorf("options (-want +got):\n%s", d)
		}
		for _, o := range qs[0].Options {
			if o.Description == "" {
				t.Errorf("option %q has no description", o.Label)
			}
		}
	})
	t.Run("GH-64_adopt_sets_the_branch_and_PR_and_gates_again", func(t *testing.T) {
		e := newEnv(t)
		e.adoptWait(t, adoptHead)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, taskID); got.Branch != adoptHead || got.PR != 42 || got.State != model.TaskRunning {
			t.Errorf("task = branch %q PR %d state %s, want %q 42 running", got.Branch, got.PR, got.State, adoptHead)
		}
		if got := len(e.events(t, model.EventGateRetried)); got != 1 {
			t.Errorf("gate_retried events = %d, want 1", got)
		}
	})
	t.Run("GH-64_adopting_a_branch_the_question_did_not_name_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.adoptWait(t, adoptHead)
		err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return adoptTx(ctx, tx, taskID, "feat/other", "")
		})
		if !errors.Is(err, ErrNotWaiting) {
			t.Errorf("adoptTx = %v, want ErrNotWaiting", err)
		}
	})
	t.Run("GH-64_adopt_needs_a_waiting_task", func(t *testing.T) {
		e := newEnv(t)
		err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return adoptTx(ctx, tx, taskID, adoptHead, "")
		})
		if !errors.Is(err, ErrNotWaiting) {
			t.Errorf("adoptTx = %v, want ErrNotWaiting", err)
		}
	})
}
