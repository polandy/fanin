package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// gatedLeaveLabel is the gated question's acknowledging option.
const gatedLeaveLabel = "Leave it"

// gatedBackAt is gatedAt with the three options askGated offers, Send it back third.
func (e *env) gatedBackAt(t *testing.T, gated string) {
	t.Helper()
	e.gatedBackFor(t, gated, askedHead)
}

// gatedBackFor is gatedBackAt with the question asked for head.
func (e *env) gatedBackFor(t *testing.T, gated, head string) {
	t.Helper()
	ctx := context.Background()
	if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, taskID, model.TaskGating, "gated"); err != nil {
			return err
		}
		return tx.SetLoopState(ctx, store.LoopState{TaskID: taskID, GatedHead: gated})
	}); err != nil {
		t.Fatal(err)
	}
	e.askGatedBack(t, head)
}

// askGatedBack asks the gated question with Send it back for head.
func (e *env) askGatedBack(t *testing.T, head string) {
	t.Helper()
	if _, err := e.svc.AskNote(context.Background(), model.OwnerQuestion{Cause: model.StopGuard, TaskID: taskID,
		Project: proj, Kind: model.QuestionGated, Question: "alpha: PR #7 is green and waits for your go", Head: head,
		Options: []model.Option{{Label: model.GatedGo}, {Label: gatedLeaveLabel},
			{Label: model.GatedSendBack, FreeText: true}}}); err != nil {
		t.Fatal(err)
	}
}

// setGatedHead stores head as the task's gated head.
func (e *env) setGatedHead(t *testing.T, head string) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLoopState(ctx, store.LoopState{TaskID: taskID, GatedHead: head})
	}); err != nil {
		t.Fatal(err)
	}
}

// sentBack are the owner_sent_back events.
func (e *env) sentBack(t *testing.T) []model.Event {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == model.EventOwnerSentBack {
			out = append(out, ev)
		}
	}
	return out
}

// see SCENARIOS MG-51
func TestGatedSendBack(t *testing.T) {
	ctx := context.Background()
	t.Run("MG-51_send_it_back_with_a_text_records_the_finding_for_the_asked_head_and_closes_the_question", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		d, err := e.svc.AnswerText(ctx, taskID, "3", "  the rate limit guard got looser; add the failure test  ", Ref{})
		if err != nil {
			t.Fatal(err)
		}
		if d.Text != model.GatedSendBack {
			t.Errorf("delivery text = %q, want %q", d.Text, model.GatedSendBack)
		}
		got := e.sentBack(t)
		if len(got) != 1 || got[0].Attrs[model.AttrHead] != askedHead ||
			got[0].Detail != "the rate limit guard got looser; add the failure test" {
			t.Fatalf("owner_sent_back = %+v, want one for %s with the trimmed text", got, askedHead)
		}
		if n := len(e.openOf(t, taskID)); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
		if heads := e.goHeads(t); len(heads) != 0 {
			t.Errorf("owner_go heads = %v, want none: sending back is no go", heads)
		}
	})
	t.Run("MG-51_the_text_alone_picks_send_it_back", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if _, err := e.svc.AnswerText(ctx, taskID, "", "missing failure test", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.sentBack(t); len(got) != 1 {
			t.Errorf("owner_sent_back = %d events, want 1", len(got))
		}
	})
	for _, tc := range []struct{ name, raw, text string }{
		{"MG-51_send_it_back_without_a_text_is_refused", "3", ""},
		{"MG-51_send_it_back_with_a_blank_text_is_refused", "3", "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.gatedBackAt(t, askedHead)
			_, err := e.svc.AnswerText(ctx, taskID, tc.raw, tc.text, Ref{})
			if !errors.Is(err, ErrInvalidAnswer) || !strings.Contains(err.Error(), model.GatedSendBack) ||
				!strings.Contains(err.Error(), "takes text") {
				t.Fatalf("answer = %v, want ErrInvalidAnswer saying %q takes text", err, model.GatedSendBack)
			}
			if got := e.sentBack(t); len(got) != 0 {
				t.Errorf("owner_sent_back = %d events, want none", len(got))
			}
			if n := len(e.openOf(t, taskID)); n != 1 {
				t.Errorf("open questions = %d, want the gated question still open", n)
			}
		})
	}
	t.Run("MG-51_send_it_back_for_a_head_that_moved_is_refused_and_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, movedHead)
		_, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{})
		if !errors.Is(err, ErrHeadMoved) {
			t.Fatalf("answer = %v, want ErrHeadMoved", err)
		}
		if got := e.sentBack(t); len(got) != 0 {
			t.Errorf("owner_sent_back = %d events, want none", len(got))
		}
	})
	t.Run("MG-51_send_it_back_on_a_task_that_left_gating_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, taskID, model.TaskRunning, "back to work")
		}); err != nil {
			t.Fatal(err)
		}
		_, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{})
		if !errors.Is(err, ErrNotReady) {
			t.Fatalf("answer = %v, want ErrNotReady", err)
		}
		if got := e.sentBack(t); len(got) != 0 {
			t.Errorf("owner_sent_back = %d events, want none", len(got))
		}
	})
	t.Run("MG-51_a_question_without_a_head_sends_back_the_gated_head", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackFor(t, movedHead, "")
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.sentBack(t); len(got) != 1 || got[0].Attrs[model.AttrHead] != movedHead {
			t.Errorf("owner_sent_back = %+v, want one for the gated head %s", got, movedHead)
		}
	})
	t.Run("MG-51_send_it_back_without_any_known_head_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackFor(t, "", "")
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); !errors.Is(err, ErrNotReady) {
			t.Fatalf("answer = %v, want ErrNotReady", err)
		}
		if got := e.sentBack(t); len(got) != 0 {
			t.Errorf("owner_sent_back = %d events, want none", len(got))
		}
	})
	t.Run("MG-51_send_it_back_after_a_go_for_that_head_is_refused_and_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if err := e.svc.Go(ctx, taskID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); !errors.Is(err, ErrNotReady) {
			t.Fatalf("answer = %v, want ErrNotReady: the go may merge that head", err)
		}
		if got := e.sentBack(t); len(got) != 0 {
			t.Errorf("owner_sent_back = %d events, want none", len(got))
		}
	})
	t.Run("MG-51_send_it_back_on_a_task_without_a_pr_shape_is_refused", func(t *testing.T) {
		e := newEnv(t)
		const study model.TaskID = "study"
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: study, Project: proj, Title: "study", Shape: model.ShapeAnalysis}); err != nil {
				return err
			}
			for _, state := range []model.TaskState{model.TaskRunning, model.TaskGating} {
				if err := tx.SetTaskState(ctx, study, state, "gated"); err != nil {
					return err
				}
			}
			return tx.SetLoopState(ctx, store.LoopState{TaskID: study, GatedHead: askedHead})
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AskNote(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: study, Project: proj,
			Kind: model.QuestionGated, Question: "Task study: PR #8 is green but neither merges nor waits for your go",
			Head: askedHead, Options: []model.Option{{Label: model.GatedGo}, {Label: gatedLeaveLabel},
				{Label: model.GatedSendBack, FreeText: true}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AnswerText(ctx, study, "3", "fix it", Ref{}); !errors.Is(err, ErrNotReady) {
			t.Fatalf("answer = %v, want ErrNotReady: only a PR task's worker is sent back", err)
		}
		if got := e.sentBack(t); len(got) != 0 {
			t.Errorf("owner_sent_back = %d events, want none", len(got))
		}
	})
	t.Run("MG-51_a_note_for_the_next_run_on_send_it_back_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		note := "also this"
		if _, err := e.svc.AnswerNote(ctx, taskID, "3", "fix it", &note, Ref{}); !errors.Is(err, ErrNoNextRun) {
			t.Fatalf("answer = %v, want ErrNoNextRun", err)
		}
	})
}

// see SCENARIOS MG-52
func TestSentBackHeadGetsNoGo(t *testing.T) {
	ctx := context.Background()
	t.Run("MG-52_a_go_for_the_head_the_owner_sent_back_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatal(err)
		}
		err := e.svc.Go(ctx, taskID)
		if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "sent") {
			t.Fatalf("Go = %v, want ErrNotReady naming the send back", err)
		}
		if heads := e.goHeads(t); len(heads) != 0 {
			t.Errorf("owner_go heads = %v, want none", heads)
		}
	})
	t.Run("MG-52_a_go_requested_for_the_old_head_is_void", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		c, err := e.svc.RequestGo(ctx, taskID, model.ConfirmAsk{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrNotReady) {
			t.Fatalf("Approve = %v, want ErrNotReady", err)
		}
		if heads := e.goHeads(t); len(heads) != 0 {
			t.Errorf("owner_go heads = %v, want none", heads)
		}
		pending, err := e.svc.Confirmations(ctx, model.ConfirmPending)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) != 0 {
			t.Errorf("pending confirmations = %v, want the go closed", pending)
		}
	})
	t.Run("MG-52_a_go_asked_before_the_send_back_is_refused_for_the_new_head_too", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		c, err := e.svc.RequestGo(ctx, taskID, model.ConfirmAsk{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatal(err)
		}
		e.setGatedHead(t, movedHead)
		if err := e.svc.Approve(ctx, c.ID); !errors.Is(err, ErrNotReady) {
			t.Fatalf("Approve = %v, want ErrNotReady: the send back voids the go asked before it", err)
		}
		if heads := e.goHeads(t); len(heads) != 0 {
			t.Errorf("owner_go heads = %v, want none", heads)
		}
	})
	t.Run("MG-52_a_go_on_an_older_head_the_owner_sent_back_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatal(err)
		}
		e.setGatedHead(t, movedHead)
		e.askGatedBack(t, movedHead)
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix that too", Ref{}); err != nil {
			t.Fatal(err)
		}
		e.setGatedHead(t, askedHead)
		if err := e.svc.Go(ctx, taskID); !errors.Is(err, ErrNotReady) {
			t.Fatalf("Go on the older sent back head = %v, want ErrNotReady", err)
		}
	})
	t.Run("MG-52_send_it_back_while_the_merge_call_of_that_head_runs_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMergeCalled, Project: proj, TaskID: taskID,
				Attrs: model.Attrs{model.AttrHead: askedHead}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{})
		if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "merge") {
			t.Fatalf("answer = %v, want ErrNotReady naming the merge under way", err)
		}
		if got := e.sentBack(t); len(got) != 0 {
			t.Errorf("owner_sent_back = %d events, want none", len(got))
		}
	})
	t.Run("MG-52_send_it_back_is_taken_again_once_the_merge_call_of_that_head_failed", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		for _, typ := range []model.EventType{model.EventMergeCalled, model.EventMergeCallFailed} {
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: proj, TaskID: taskID,
					Attrs: model.Attrs{model.AttrHead: askedHead}})
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatalf("answer after the failed merge call = %v, want it taken", err)
		}
		if got := e.sentBack(t); len(got) != 1 {
			t.Errorf("owner_sent_back = %d events, want one", len(got))
		}
	})
	t.Run("MG-52_a_go_for_a_new_head_after_the_send_back_is_taken", func(t *testing.T) {
		e := newEnv(t)
		e.gatedBackAt(t, askedHead)
		if _, err := e.svc.AnswerText(ctx, taskID, "3", "fix it", Ref{}); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetLoopState(ctx, store.LoopState{TaskID: taskID, GatedHead: movedHead})
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Go(ctx, taskID); err != nil {
			t.Fatalf("Go on the new head = %v, want it taken", err)
		}
	})
}
