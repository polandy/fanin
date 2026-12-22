package ask

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	proj      = "alpha"
	taskID    = model.TaskID("t1")
	runID     = model.RunID("r1")
	testToken = "run-secret"
	optShip   = "ship"
	optWait   = "wait"
)

// promptDeliverer accepts every delivery; a tool answer travels in the tool result, not the pane.
type promptDeliverer struct{}

func (promptDeliverer) Deliver(context.Context, owner.Delivery) error { return nil }

type env struct {
	st    *store.Store
	owner *owner.Service
	svc   *Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1, Token: testToken})
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	o := owner.New(st, promptDeliverer{}, nil)
	svc, err := New(Deps{Runs: report.New(st, clk, nil), Questions: o})
	if err != nil {
		t.Fatal(err)
	}
	return &env{st: st, owner: o, svc: svc}
}

func question(text bool) faninmcp.Ask {
	return faninmcp.Ask{Question: "ship the cache now?", Recommended: 1, AllowText: text, Class: faninmcp.ClassRelease,
		Options: []faninmcp.AskOption{{Label: optShip, Description: "merge today"}, {Label: optWait}}}
}

// askAsync calls Ask in the background once the question is stored; it returns the question's ID and the answer.
func (e *env) askAsync(t *testing.T, in faninmcp.Ask) (string, <-chan result) {
	t.Helper()
	asked := make(chan string, 1)
	e.svc.asked = func(id string) { asked <- id }
	ch := make(chan result, 1)
	go func() {
		a, err := e.svc.Ask(context.Background(), runID, testToken, in)
		ch <- result{a, err}
	}()
	select {
	case id := <-asked:
		return id, ch
	case r := <-ch:
		t.Fatalf("Ask ended before it stored the question: %+v %v", r.a, r.err)
		return "", nil
	}
}

type result struct {
	a   faninmcp.AskAnswer
	err error
}

func TestAsk(t *testing.T) {
	ctx := context.Background()
	t.Run("AW-24_option_answer_is_the_tool_result", func(t *testing.T) {
		e := newEnv(t)
		id, ch := e.askAsync(t, question(false))
		q, err := e.st.Question(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := model.OwnerQuestion{Cause: model.StopRelease, ID: id, TaskID: taskID, RunID: runID, Project: proj, Kind: model.QuestionTool,
			Question: "ship the cache now?", Recommended: 0, TaskRevision: q.TaskRevision, AskedAt: q.AskedAt,
			Options: []model.Option{{Label: optShip, Description: "merge today"}, {Label: optWait}}}
		if diff := cmp.Diff(want, q); diff != "" {
			t.Errorf("stored question (-want +got):\n%s", diff)
		}
		if _, err := e.owner.Answer(ctx, taskID, "2", owner.Ref{QuestionID: id}); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		r := <-ch
		wantA := faninmcp.AskAnswer{QuestionID: id, Answer: optWait, Option: 2, Owner: true}
		if r.err != nil || r.a != wantA {
			t.Errorf("Ask = %+v %v, want %+v", r.a, r.err, wantA)
		}
	})
	t.Run("AW-25_free_text_answer_is_the_tool_result", func(t *testing.T) {
		e := newEnv(t)
		id, ch := e.askAsync(t, question(true))
		if _, err := e.owner.AnswerText(ctx, taskID, "", "use redis", owner.Ref{QuestionID: id}); err != nil {
			t.Fatalf("AnswerText: %v", err)
		}
		r := <-ch
		wantA := faninmcp.AskAnswer{QuestionID: id, Answer: "use redis", Owner: true}
		if r.err != nil || r.a != wantA {
			t.Errorf("Ask = %+v %v, want %+v", r.a, r.err, wantA)
		}
	})
	t.Run("AW-26_question_closed_by_fanin_is_no_owner_answer", func(t *testing.T) {
		e := newEnv(t)
		id, ch := e.askAsync(t, question(false))
		if _, err := e.owner.AnsweredInPane(ctx, runID); err != nil {
			t.Fatal(err)
		}
		r := <-ch
		wantA := faninmcp.AskAnswer{QuestionID: id, Answer: owner.AnsweredInPaneAnswer}
		if r.err != nil || r.a != wantA {
			t.Errorf("Ask = %+v %v, want %+v", r.a, r.err, wantA)
		}
		if _, err := e.owner.Answer(ctx, taskID, "1", owner.Ref{QuestionID: id}); !errors.Is(err, owner.ErrStaleAnswer) {
			t.Errorf("owner answer to the closed question = %v, want ErrStaleAnswer", err)
		}
	})
	t.Run("AW-27_worker_ends_while_the_question_is_open", func(t *testing.T) {
		e := newEnv(t)
		_, ch := e.askAsync(t, question(false))
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, runID, model.RunCanceled, "canceled by the owner")
		}); err != nil {
			t.Fatal(err)
		}
		r := <-ch
		if r.err != nil || r.a.Owner || !strings.HasPrefix(r.a.Answer, store.RunEndedAnswer) {
			t.Errorf("Ask = %+v %v, want closed with %q", r.a, r.err, store.RunEndedAnswer)
		}
		open, err := e.st.OpenQuestions(ctx)
		if err != nil || len(open) != 0 {
			t.Errorf("open questions %+v %v, want none", open, err)
		}
	})
	t.Run("AW-27_ended_run_cannot_ask", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, runID, model.RunCanceled, "")
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Ask(ctx, runID, testToken, question(false)); !errors.Is(err, report.ErrStaleRun) {
			t.Errorf("Ask from an ended run = %v, want ErrStaleRun", err)
		}
	})
	t.Run("AW-28_wrong_token_asks_nothing", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.Ask(ctx, runID, "guess", question(false)); !errors.Is(err, report.ErrToken) {
			t.Errorf("Ask with a wrong token = %v, want ErrToken", err)
		}
		if open, err := e.st.OpenQuestions(ctx); err != nil || len(open) != 0 {
			t.Errorf("open questions %+v %v, want none", open, err)
		}
	})
}

// TestAskClasses covers SCENARIOS OA-45: a routine question is refused with the fanin_decide instruction and opens
// nothing; each owner-only class still reaches the owner.
func TestAskClasses(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-45_routine_question_opens_no_question_and_moves_no_task", func(t *testing.T) {
		e := newEnv(t)
		in := question(false)
		in.Class = ""
		before, err := e.st.Events(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		a, err := e.svc.Ask(ctx, runID, testToken, in)
		if err != nil || !a.Routine || a.Owner || !strings.Contains(a.Answer, "fanin_decide") || a.QuestionID != "" {
			t.Fatalf("Ask = %+v, %v; want a routine refusal naming fanin_decide", a, err)
		}
		if qs, err := e.st.OpenQuestions(ctx); err != nil || len(qs) != 0 {
			t.Errorf("open questions = %+v, %v; want none", qs, err)
		}
		if qs, err := e.st.TaskQuestions(ctx, taskID); err != nil || len(qs) != 0 {
			t.Errorf("stored questions = %+v, %v; want none", qs, err)
		}
		if task, err := e.st.Task(ctx, taskID); err != nil || task.State != model.TaskRunning {
			t.Errorf("task = %s, %v; want running", task.State, err)
		}
		if after, err := e.st.Events(ctx, taskID); err != nil || len(after) != len(before) {
			t.Errorf("events = %d, %v; want the %d from before", len(after), err, len(before))
		}
	})
	for _, c := range faninmcp.NonRoutineClasses {
		t.Run("OA-45_class_"+c.Key+"_reaches_the_owner", func(t *testing.T) {
			e := newEnv(t)
			in := question(false)
			in.Class = c.Key
			id, ch := e.askAsync(t, in)
			if q, err := e.st.Question(ctx, id); err != nil || q.Answer != "" || q.Cause != model.StopCause(c.Key) {
				t.Fatalf("question = %+v, %v; want it open with cause %q (AU-1)", q, err, c.Key)
			}
			if _, err := e.owner.Answer(ctx, taskID, "1", owner.Ref{QuestionID: id}); err != nil {
				t.Fatalf("Answer: %v", err)
			}
			if r := <-ch; r.err != nil || !r.a.Owner || r.a.Routine {
				t.Errorf("Ask = %+v, %v; want the owner's answer", r.a, r.err)
			}
		})
	}
	t.Run("OA-45_unknown_class_is_refused_and_opens_nothing", func(t *testing.T) {
		e := newEnv(t)
		in := question(false)
		in.Class = "scope"
		if _, err := e.svc.Ask(ctx, runID, testToken, in); !errors.Is(err, model.ErrInvalidQuestion) {
			t.Fatalf("Ask = %v, want ErrInvalidQuestion", err)
		}
		if qs, err := e.st.TaskQuestions(ctx, taskID); err != nil || len(qs) != 0 {
			t.Errorf("stored questions = %+v, %v; want none", qs, err)
		}
	})
}

func TestAskValidation(t *testing.T) {
	long := strings.Repeat("x", faninmcp.AskQuestionCap+1)
	cases := []struct {
		name string
		edit func(*faninmcp.Ask)
	}{
		{"AW-28_no_recommendation", func(a *faninmcp.Ask) { a.Recommended = 0 }},
		{"AW-28_recommendation_past_the_options", func(a *faninmcp.Ask) { a.Recommended = 3 }},
		{"AW-28_one_option", func(a *faninmcp.Ask) { a.Options = a.Options[:1] }},
		{"AW-28_duplicate_labels", func(a *faninmcp.Ask) { a.Options[1].Label = optShip }},
		{"AW-28_empty_question", func(a *faninmcp.Ask) { a.Question = " " }},
		{"AW-28_question_too_long", func(a *faninmcp.Ask) { a.Question = long }},
		{"AW-28_label_too_long", func(a *faninmcp.Ask) { a.Options[0].Label = long[:faninmcp.AskLabelCap+1] }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			in := question(false)
			tc.edit(&in)
			if _, err := e.svc.Ask(context.Background(), runID, testToken, in); !errors.Is(err, model.ErrInvalidQuestion) {
				t.Fatalf("Ask = %v, want ErrInvalidQuestion", err)
			}
			if open, err := e.st.OpenQuestions(context.Background()); err != nil || len(open) != 0 {
				t.Errorf("open questions %+v %v, want none", open, err)
			}
		})
	}
}

func scopeQuestion(paths ...string) faninmcp.Ask {
	return faninmcp.Ask{Question: "fanin/scope is red; widen?", Recommended: 1, WidenPaths: paths,
		Options: []faninmcp.AskOption{{Label: model.ScopeWiden}, {Label: optWait}}}
}

func TestAskScope(t *testing.T) {
	ctx := context.Background()
	t.Run("SC-3_scope_question_needs_no_class_and_widens_on_the_widen_option", func(t *testing.T) {
		e := newEnv(t)
		id, ch := e.askAsync(t, scopeQuestion("docs/dev/"))
		q, err := e.st.Question(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if q.Kind != model.QuestionScope || !cmp.Equal(q.WidenPaths, []string{"docs/dev/"}) {
			t.Fatalf("question = %+v, want a scope question carrying docs/dev/", q)
		}
		if _, err := e.owner.Answer(ctx, taskID, "1", owner.Ref{QuestionID: id}); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		if r := <-ch; r.err != nil || r.a.Answer != model.ScopeWiden {
			t.Errorf("Ask = %+v %v, want the widen answer", r.a, r.err)
		}
		task, err := e.st.Task(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if !cmp.Equal(task.AllowedPaths, []string{"docs/dev/"}) {
			t.Errorf("allowed_paths = %v, want [docs/dev/]", task.AllowedPaths)
		}
	})
	t.Run("SC-3_scope_question_with_an_invalid_glob_is_refused", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.Ask(ctx, runID, testToken, scopeQuestion("/etc/passwd")); !errors.Is(err, model.ErrInvalidQuestion) {
			t.Fatalf("Ask = %v, want ErrInvalidQuestion", err)
		}
	})
}

const (
	allowedDigest = "internal/digest/**"
	newSched      = "internal/sched/**"
)

func (e *env) allow(t *testing.T, paths ...string) {
	t.Helper()
	err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskAllowedPaths(ctx, taskID, paths)
	})
	if err != nil {
		t.Fatalf("SetTaskAllowedPaths: %v", err)
	}
}

func TestAskScopeOffersOnlyNewPaths(t *testing.T) {
	ctx := context.Background()
	t.Run("SC-25_request_naming_an_allowed_and_a_new_path_offers_only_the_new_one", func(t *testing.T) {
		e := newEnv(t)
		e.allow(t, allowedDigest)
		in := scopeQuestion(allowedDigest)
		in.Question = "Widen allowed_paths to internal/digest/**? I also need `" + newSched + "`."
		id, ch := e.askAsync(t, in)
		q, err := e.st.Question(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !cmp.Equal(q.WidenPaths, []string{newSched}) {
			t.Fatalf("widen_paths = %v, want only %s", q.WidenPaths, newSched)
		}
		if _, err := e.owner.Answer(ctx, taskID, "1", owner.Ref{QuestionID: id}); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		<-ch
		task, err := e.st.Task(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if !cmp.Equal(task.AllowedPaths, []string{allowedDigest, newSched}) {
			t.Errorf("allowed_paths = %v, want the old glob plus exactly %s", task.AllowedPaths, newSched)
		}
	})
	t.Run("SC-25_request_naming_only_allowed_paths_opens_no_question", func(t *testing.T) {
		e := newEnv(t)
		e.allow(t, allowedDigest)
		a, err := e.svc.Ask(ctx, runID, testToken, scopeQuestion("internal/digest/x.go", allowedDigest))
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if a.Owner || a.QuestionID != "" || !strings.Contains(a.Answer, "already") {
			t.Errorf("answer = %+v, want the already-allowed note and no question", a)
		}
		if _, err := e.st.OpenTaskQuestion(ctx, taskID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("open question = %v, want none", err)
		}
	})
}

// see SCENARIOS SC-31
func TestAskScopeBraces(t *testing.T) {
	ctx := context.Background()
	const brace = "cmd/fanin/testdata/config-effective-{alpha,beta}.{json,yaml}.golden"
	t.Run("SC-31_a_brace_pattern_is_stored_expanded_never_literally", func(t *testing.T) {
		e := newEnv(t)
		id, ch := e.askAsync(t, scopeQuestion("cmd/fanin/testdata/config-effective-alpha.json.golden", brace))
		q, err := e.st.Question(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"cmd/fanin/testdata/config-effective-alpha.json.golden",
			"cmd/fanin/testdata/config-effective-alpha.yaml.golden",
			"cmd/fanin/testdata/config-effective-beta.json.golden",
			"cmd/fanin/testdata/config-effective-beta.yaml.golden"}
		if d := cmp.Diff(want, q.WidenPaths); d != "" {
			t.Errorf("widen_paths (-want +got):\n%s", d)
		}
		if _, err := e.owner.Answer(ctx, taskID, "2", owner.Ref{QuestionID: id}); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		<-ch
	})
	t.Run("SC-31_only_unexpandable_braces_are_refused", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.Ask(ctx, runID, testToken, scopeQuestion("docs/{a,{b,c}}.md")); !errors.Is(err,
			model.ErrInvalidQuestion) {
			t.Fatalf("Ask = %v, want ErrInvalidQuestion", err)
		}
	})
}
