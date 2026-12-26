package ask

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// see SCENARIOS SC-59
func TestAskScopeHint(t *testing.T) {
	ctx := context.Background()
	hinted := func(t *testing.T) *env {
		t.Helper()
		e := newEnv(t)
		e.allow(t, ownFile)
		e.svc.d.Config = config.Config{Projects: []config.Project{{Name: proj, ScopeMode: config.ScopeAdvise}}}
		return e
	}
	t.Run("SC-59_a_scope_question_is_answered_at_once_and_none_is_opened", func(t *testing.T) {
		e := hinted(t)
		a, err := e.svc.Ask(ctx, runID, testToken, scopeQuestion(widenFile))
		if err != nil || !a.Routine || !strings.Contains(a.Text(), widenFile) || !strings.Contains(a.Text(), "go on") {
			t.Errorf("Ask = %+v, %v; want to go on with %s", a, err, widenFile)
		}
		if qs, err := e.st.TaskQuestions(ctx, taskID); err != nil || len(qs) != 0 {
			t.Errorf("questions = %+v, %v; want none", qs, err)
		}
	})
	t.Run("SC-65_a_question_on_a_protected_file_is_asked_with_that_file_alone", func(t *testing.T) {
		e := hinted(t)
		id, ch := e.askAsync(t, scopeQuestion(widenFile, "Makefile"))
		q, err := e.st.Question(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{"Makefile"}, q.WidenPaths); d != "" || q.Kind != model.QuestionScope {
			t.Errorf("question of kind %s, widen_paths (-want +got):\n%s", q.Kind, d)
		}
		if _, err := e.owner.Answer(ctx, taskID, "1", owner.Ref{QuestionID: id}); err != nil {
			t.Fatal(err)
		}
		if r := <-ch; r.err != nil || !r.a.Owner {
			t.Errorf("Ask = %+v, %v; want the owner's answer", r.a, r.err)
		}
	})
	t.Run("SC-59_an_owner_only_question_is_still_asked_without_the_paths", func(t *testing.T) {
		e := hinted(t)
		in := question(false)
		in.WidenPaths = []string{widenFile}
		id, ch := e.askAsync(t, in)
		q, err := e.st.Question(ctx, id)
		if err != nil || q.Kind != model.QuestionTool || len(q.WidenPaths) != 0 {
			t.Errorf("question = %+v, %v; want a tool question without paths", q, err)
		}
		if _, err := e.owner.Answer(ctx, taskID, "1", owner.Ref{QuestionID: id}); err != nil {
			t.Fatal(err)
		}
		if r := <-ch; r.err != nil || !r.a.Owner {
			t.Errorf("Ask = %+v, %v; want the owner's answer", r.a, r.err)
		}
	})
	t.Run("SC-60_a_waiting_worker_is_told_to_go_on_when_its_question_is_superseded", func(t *testing.T) {
		e, id, ch := askScope(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return owner.SupersedeScopeTx(ctx, tx, taskID)
		}); err != nil {
			t.Fatal(err)
		}
		r := <-ch
		want := faninmcp.AskAnswer{QuestionID: id, Answer: model.ScopeHinted, Routine: true}
		if r.err != nil || r.a != want || !strings.Contains(r.a.Text(), "go on") || strings.Contains(r.a.Text(), "blocked") {
			t.Errorf("Ask = %+v, %v; want %+v", r.a, r.err, want)
		}
	})
}
