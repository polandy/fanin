package ask

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	ownFile    = "internal/a/a.go"
	widenFile  = "internal/b/b.go"
	widenFile2 = "docs/dev/b.md"
)

// askScope asks the run's scope question on a task that owns ownFile only.
func askScope(t *testing.T) (*env, string, <-chan result) {
	t.Helper()
	e := newEnv(t)
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskAllowedPaths(ctx, taskID, []string{ownFile})
	}); err != nil {
		t.Fatalf("seed scope: %v", err)
	}
	id, ch := e.askAsync(t, faninmcp.Ask{Question: "widen for the fix?", Recommended: 1,
		WidenPaths: []string{widenFile, widenFile2},
		Options:    []faninmcp.AskOption{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}})
	return e, id, ch
}

// selfWiden is fanind's own widening for question id; a non-nil fail ends the transaction after its writes.
func (e *env) selfWiden(t *testing.T, id string, fail error) error {
	t.Helper()
	q, err := e.st.Question(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		refusal, err := owner.AutoWidenTx(ctx, tx, owner.AutoWiden{Task: taskID, RunID: runID, Paths: q.WidenPaths,
			Enabled: true, Why: "the worker asked", Question: &q})
		if err != nil {
			return err
		}
		if refusal != "" {
			t.Errorf("AutoWidenTx refused: %s", refusal)
		}
		return fail
	})
}

func TestAskSelfWiden(t *testing.T) {
	picked := func(id string) faninmcp.AskAnswer {
		return faninmcp.AskAnswer{QuestionID: id, Answer: model.ScopeWiden, Option: 1, PickedByFanind: true,
			Widened: []string{widenFile, widenFile2}}
	}
	t.Run("SC-56_the_waiting_worker_gets_the_pick_and_the_widened_paths", func(t *testing.T) {
		e, id, ch := askScope(t)
		if err := e.selfWiden(t, id, nil); err != nil {
			t.Fatalf("widen: %v", err)
		}
		r := <-ch
		if diff := cmp.Diff(picked(id), r.a); r.err != nil || diff != "" {
			t.Errorf("Ask err %v (-want +got):\n%s", r.err, diff)
		}
	})
	t.Run("SC-56_a_failed_widening_leaves_the_question_open_and_the_call_waiting", func(t *testing.T) {
		e, id, ch := askScope(t)
		fail := errors.New("write failed")
		if err := e.selfWiden(t, id, fail); !errors.Is(err, fail) {
			t.Fatalf("widen = %v, want %v", err, fail)
		}
		open, err := e.st.OpenQuestions(context.Background())
		if err != nil || len(open) != 1 || open[0].ID != id {
			t.Fatalf("open questions = %+v %v, want %s", open, err, id)
		}
		select {
		case r := <-ch:
			t.Fatalf("Ask ended after the rollback: %+v %v", r.a, r.err)
		default:
		}
		if err := e.selfWiden(t, id, nil); err != nil {
			t.Fatalf("widen again: %v", err)
		}
		r := <-ch
		if diff := cmp.Diff(picked(id), r.a); r.err != nil || diff != "" {
			t.Errorf("Ask err %v (-want +got):\n%s", r.err, diff)
		}
	})
	t.Run("SC-56_an_ended_run_stays_a_close", func(t *testing.T) {
		e, id, ch := askScope(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, runID, model.RunFailed, "pane gone")
		}); err != nil {
			t.Fatal(err)
		}
		r := <-ch
		want := faninmcp.AskAnswer{QuestionID: id, Answer: store.RunEndedAnswer + "run " + string(runID) + " is " +
			string(model.RunFailed)}
		if diff := cmp.Diff(want, r.a); r.err != nil || diff != "" {
			t.Errorf("Ask err %v (-want +got):\n%s", r.err, diff)
		}
	})
}
