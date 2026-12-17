package owner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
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
	t.Run("OA-43_a_second_confirm_is_refused", func(t *testing.T) {
		e := newEnv(t)
		id := e.decide(t)
		if err := e.svc.ConfirmDecision(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.ConfirmDecision(ctx, id); !errors.Is(err, ErrDecisionResolved) {
			t.Errorf("second confirm err = %v, want ErrDecisionResolved", err)
		}
	})
	t.Run("OA-96_overturn_of_a_confirmed_decision_queues_a_follow_up_even_with_a_live_run", func(t *testing.T) {
		e := newEnv(t)
		fu := &fakeFollowUps{}
		e.svc.SetFollowUps(fu)
		e.liveRun(t)
		id := e.decide(t)
		if err := e.svc.ConfirmDecision(ctx, id); err != nil {
			t.Fatal(err)
		}
		out, err := e.svc.OverturnDecision(ctx, id, "use parse")
		if err != nil || out.FollowUp == "" || fu.calls != 1 || len(e.del.got) != 0 {
			t.Fatalf("Overturn = %+v, %v; follow-ups %d, deliveries %d; want one follow-up and no delivery", out, err,
				fu.calls, len(e.del.got))
		}
		if d := e.decision(t, id); d.State != model.DecisionOverturned || d.FollowUp != out.FollowUp {
			t.Errorf("decision = %+v, want overturned with the follow-up", d)
		}
		if _, err := e.svc.OverturnDecision(ctx, id, "again"); !errors.Is(err, ErrDecisionResolved) {
			t.Errorf("second overturn err = %v, want ErrDecisionResolved", err)
		}
	})
	t.Run("OA-44 OA-65_overturn_while_the_run_is_live_delivers_the_correction", func(t *testing.T) {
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
			!strings.Contains(e.del.got[0].Prompt(), "use parse") || !strings.Contains(e.del.got[0].Prompt(), SpecUpdate) {
			t.Fatalf("deliveries = %+v, want one prompt with the correction to run %s", e.del.got, runID)
		}
		if d := e.decision(t, id); d.State != model.DecisionOverturned || d.Text != "use parse" || d.FollowUp != "" {
			t.Errorf("decision = %+v, want overturned with the text and no follow-up", d)
		}
	})
	t.Run("OA-44 OA-65_overturn_after_the_run_queues_a_linked_follow_up", func(t *testing.T) {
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
			!strings.Contains(fu.text, "parse or read?") || !strings.Contains(fu.text, SpecUpdate) {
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
		if d := e.decision(t, id); d.State != model.DecisionPending {
			t.Errorf("decision = %+v, want it still pending after every failure", d)
		}
	})
}

// decideMore stores another open decision on task t1 and returns its ID.
func (e *env) decideMore(t *testing.T, question string) string {
	t.Helper()
	var id string
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: taskID, RunID: runID, Question: question,
			Options: []model.Option{{Label: "a"}, {Label: "b"}}, Chosen: 0, Why: "simplest"})
		return err
	}); err != nil {
		t.Fatalf("AddDecision: %v", err)
	}
	return id
}

func outcomes(rs []DecisionResult) map[string]DecisionOutcome {
	out := map[string]DecisionOutcome{}
	for _, r := range rs {
		out[r.ID] = r.Outcome
	}
	return out
}

func TestConfirmDecisions(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-56_a_mixed_batch_names_each_outcome", func(t *testing.T) {
		e := newEnv(t)
		open, resolved := e.decide(t), e.decideMore(t, "second?")
		if err := e.svc.ConfirmDecision(ctx, resolved); err != nil {
			t.Fatal(err)
		}
		rs, err := e.svc.ConfirmDecisions(ctx, []string{open, resolved, unknown})
		if err != nil {
			t.Fatalf("ConfirmDecisions: %v", err)
		}
		want := map[string]DecisionOutcome{open: DecisionConfirmedNow, resolved: DecisionAlreadyResolved, unknown: DecisionUnknown}
		if diff := cmp.Diff(want, outcomes(rs)); diff != "" {
			t.Errorf("outcomes mismatch (-want +got):\n%s", diff)
		}
		if len(rs) != 3 || rs[0].ID != open || rs[1].ID != resolved || rs[2].ID != unknown {
			t.Errorf("results = %+v, want the request order", rs)
		}
		if d := e.decision(t, open); d.State != model.DecisionConfirmed {
			t.Errorf("open decision state = %s, want confirmed", d.State)
		}
	})
	t.Run("OA-56_logs_one_decision_reviewed_per_confirmed_decision_and_none_for_the_rest", func(t *testing.T) {
		e := newEnv(t)
		a, b := e.decide(t), e.decideMore(t, "second?")
		if err := e.svc.ConfirmDecision(ctx, b); err != nil {
			t.Fatal(err)
		}
		before := e.reviewed(t)
		if _, err := e.svc.ConfirmDecisions(ctx, []string{a, b, unknown}); err != nil {
			t.Fatal(err)
		}
		if got := e.reviewed(t) - before; got != 1 {
			t.Errorf("decision_reviewed added = %d, want 1 (only the open one)", got)
		}
	})
	t.Run("OA-56_a_decision_that_arrived_after_the_list_is_not_confirmed", func(t *testing.T) {
		e := newEnv(t)
		shown := e.decide(t)
		late := e.decideMore(t, "arrived later?")
		if _, err := e.svc.ConfirmDecisions(ctx, []string{shown}); err != nil {
			t.Fatal(err)
		}
		if d := e.decision(t, late); d.State != model.DecisionPending {
			t.Errorf("late decision state = %s, want it still pending", d.State)
		}
	})
	t.Run("OA-56_an_empty_list_is_refused", func(t *testing.T) {
		e := newEnv(t)
		if _, err := e.svc.ConfirmDecisions(ctx, nil); !errors.Is(err, ErrInvalidAnswer) {
			t.Errorf("err = %v, want ErrInvalidAnswer", err)
		}
	})
	t.Run("OA-56_a_store_error_mid_batch_is_reported_per_decision_and_never_hides_the_rest", func(t *testing.T) {
		var failNow atomic.Bool
		path := storetest.Path(t)
		hook := func(_ int, _ string) error {
			if failNow.Swap(false) {
				return errDisk
			}
			return nil
		}
		st := storetest.OpenFile(t, path, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)), hook)
		if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "build", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 3)
		for i := range ids {
			if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				var err error
				ids[i], err = tx.AddDecision(ctx, model.Decision{TaskID: taskID, RunID: runID, Question: "q?",
					Options: []model.Option{{Label: "a"}, {Label: "b"}}, Chosen: 0, Why: "w"})
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		svc := New(st, &fakeDeliverer{}, nil)
		failNow.Store(true)
		// the hook fails the next write: the first confirm
		rs, err := svc.ConfirmDecisions(ctx, ids)
		if err != nil {
			t.Fatalf("ConfirmDecisions: %v", err)
		}
		if len(rs) != 3 || rs[0].Outcome != DecisionFailed || !errors.Is(rs[0].Err, errDisk) ||
			rs[1].Outcome != DecisionConfirmedNow || rs[2].Outcome != DecisionConfirmedNow {
			t.Fatalf("results = %+v, want failed (disk full), confirmed, confirmed", rs)
		}
		if d, err := st.Decision(ctx, ids[0]); err != nil || d.State != model.DecisionPending {
			t.Errorf("failed decision = %+v, %v; want it still pending", d, err)
		}
	})
}

// reviewed counts the decision_reviewed events of the store.
func (e *env) reviewed(t *testing.T) int {
	t.Helper()
	evs, err := e.st.Events(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventDecisionReviewed {
			n++
		}
	}
	return n
}

var errDisk = errors.New("disk full")
