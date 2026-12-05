package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// followUpID is the task ID the fake queues.
const followUpID model.TaskID = "alpha-2"

// fakeFollowUps records the follow-ups it queued and fails with err when set.
type fakeFollowUps struct {
	project, text string
	calls         int
	err           error
}

func (f *fakeFollowUps) QueueFollowUp(_ context.Context, project, text string) (model.TaskID, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	f.project, f.text = project, text
	return followUpID, nil
}

// decide stores one open decision on task t1 and returns its ID.
func (e *env) decide(t *testing.T) string {
	t.Helper()
	var id string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: taskID, RunID: runID, Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	}); err != nil {
		t.Fatalf("AddDecision: %v", err)
	}
	return id
}

// liveRun gives run r1 a worker agent, so a correction can reach it.
func (e *env) liveRun(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunWorker(ctx, runID, model.Worker{Agent: "a-1", Pane: "p1"})
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) endRun(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, runID, model.RunFailed, "ended")
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) decision(t *testing.T, id string) model.Decision {
	t.Helper()
	d, err := e.st.Decision(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDecisionReview(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-42_confirm_marks_the_decision_confirmed", func(t *testing.T) {
		e := newEnv(t)
		id := e.decide(t)
		if err := e.svc.ConfirmDecision(ctx, id); err != nil {
			t.Fatalf("ConfirmDecision: %v", err)
		}
		if d := e.decision(t, id); d.State != model.DecisionConfirmed || d.ResolvedAt.IsZero() {
			t.Errorf("decision = %+v, want confirmed with a resolve time", d)
		}
		if open, err := e.svc.Decisions(ctx, true); err != nil || len(open) != 0 {
			t.Errorf("open decisions = %v (%v), want none", open, err)
		}
	})
	t.Run("OA-42_confirm_of_an_unknown_decision_is_not_found", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.ConfirmDecision(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})
	t.Run("OA-43_overturn_of_a_confirmed_decision_is_refused", func(t *testing.T) {
		e := newEnv(t)
		fu := &fakeFollowUps{}
		e.svc.SetFollowUps(fu)
		id := e.decide(t)
		if err := e.svc.ConfirmDecision(ctx, id); err != nil {
			t.Fatal(err)
		}
		_, err := e.svc.OverturnDecision(ctx, id, "use parse")
		if !errors.Is(err, ErrDecisionResolved) {
			t.Fatalf("err = %v, want ErrDecisionResolved", err)
		}
		if d := e.decision(t, id); d.State != model.DecisionConfirmed || d.Text != "" {
			t.Errorf("decision = %+v, want it still confirmed", d)
		}
		if len(e.del.got) != 0 || fu.calls != 0 {
			t.Errorf("deliveries = %d, follow-ups = %d, want none", len(e.del.got), fu.calls)
		}
		if err := e.svc.ConfirmDecision(ctx, id); !errors.Is(err, ErrDecisionResolved) {
			t.Errorf("second confirm err = %v, want ErrDecisionResolved", err)
		}
	})
	t.Run("OA-44_overturn_while_the_run_is_live_delivers_the_correction", func(t *testing.T) {
		e := newEnv(t)
		fu := &fakeFollowUps{}
		e.svc.SetFollowUps(fu)
		e.liveRun(t)
		id := e.decide(t)
		out, err := e.svc.OverturnDecision(ctx, id, "use parse")
		if err != nil {
			t.Fatalf("OverturnDecision: %v", err)
		}
		if out.FollowUp != "" || fu.calls != 0 {
			t.Errorf("follow-up = %q (%d calls), want none while the run is live", out.FollowUp, fu.calls)
		}
		if len(e.del.got) != 1 || e.del.got[0].Mode != DeliverPrompt || e.del.got[0].Question.RunID != runID ||
			!strings.Contains(e.del.got[0].Prompt(), "use parse") {
			t.Fatalf("deliveries = %+v, want one prompt with the correction to run %s", e.del.got, runID)
		}
		if d := e.decision(t, id); d.State != model.DecisionOverturned || d.Text != "use parse" || d.FollowUp != "" {
			t.Errorf("decision = %+v, want overturned with the text and no follow-up", d)
		}
	})
	t.Run("OA-44_overturn_after_the_run_queues_a_linked_follow_up", func(t *testing.T) {
		e := newEnv(t)
		fu := &fakeFollowUps{}
		e.svc.SetFollowUps(fu)
		e.liveRun(t)
		e.endRun(t)
		id := e.decide(t)
		out, err := e.svc.OverturnDecision(ctx, id, "use parse")
		if err != nil {
			t.Fatalf("OverturnDecision: %v", err)
		}
		if out.FollowUp != followUpID || fu.project != proj || !strings.Contains(fu.text, "use parse") ||
			!strings.Contains(fu.text, "parse or read?") {
			t.Errorf("follow-up = %q on %q with %q, want follow-up on %s with the question and the correction",
				out.FollowUp, fu.project, fu.text, proj)
		}
		if len(e.del.got) != 0 {
			t.Errorf("deliveries = %d, want none after the run", len(e.del.got))
		}
		if d := e.decision(t, id); d.State != model.DecisionOverturned || d.FollowUp != followUpID {
			t.Errorf("decision = %+v, want overturned and linked to the follow-up", d)
		}
	})
	t.Run("OA-44_failures_record_nothing", func(t *testing.T) {
		errQueue := errors.New("queue down")
		e := newEnv(t)
		e.liveRun(t)
		id := e.decide(t)
		e.del.err = errSend
		if _, err := e.svc.OverturnDecision(ctx, id, "use parse"); !errors.Is(err, ErrDelivery) {
			t.Errorf("failed delivery err = %v, want ErrDelivery", err)
		}
		if _, err := e.svc.OverturnDecision(ctx, id, " "); !errors.Is(err, ErrInvalidAnswer) {
			t.Errorf("empty text err = %v, want ErrInvalidAnswer", err)
		}
		e.endRun(t)
		if _, err := e.svc.OverturnDecision(ctx, id, "use parse"); !errors.Is(err, ErrNoFollowUps) {
			t.Errorf("no queue err = %v, want ErrNoFollowUps", err)
		}
		e.svc.SetFollowUps(&fakeFollowUps{err: errQueue})
		if _, err := e.svc.OverturnDecision(ctx, id, "use parse"); !errors.Is(err, errQueue) {
			t.Errorf("failed queue err = %v, want the queue error", err)
		}
		if d := e.decision(t, id); d.State != model.DecisionOpen {
			t.Errorf("decision = %+v, want it still open after every failure", d)
		}
	})
}
