package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	askedHead = "abc123"
	movedHead = "def456"
)

// gatedAt puts t1 in gating with the scheduler's last gated head gated and asks a gated question for askedHead.
func (e *env) gatedAt(t *testing.T, gated string) {
	t.Helper()
	ctx := context.Background()
	if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, taskID, model.TaskGating, "gated"); err != nil {
			return err
		}
		if err := verdictAt(ctx, tx, askedHead, ""); err != nil {
			return err
		}
		return tx.SetLoopState(ctx, store.LoopState{TaskID: taskID, GatedHead: gated})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AskNote(ctx, model.OwnerQuestion{Cause: model.StopOther, TaskID: taskID, Project: proj, Kind: model.QuestionGated,
		Question: "alpha: PR #7 is green at head " + askedHead, Head: askedHead,
		Options: []model.Option{{Label: model.GatedGo}, {Label: "Leave it"}}}); err != nil {
		t.Fatal(err)
	}
}

// goHeads are the heads of the owner_go events.
func (e *env) goHeads(t *testing.T) []string {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventOwnerGo {
			out = append(out, ev.Attrs[model.AttrHead])
		}
	}
	return out
}

// see SCENARIOS MG-34
func TestGatedGoHead(t *testing.T) {
	t.Run("MG-34_go_on_the_asked_head_gives_the_go_bound_to_that_head", func(t *testing.T) {
		e := newEnv(t)
		e.gatedAt(t, askedHead)
		if _, err := e.svc.Answer(context.Background(), taskID, "1", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.goHeads(t); len(got) != 1 || got[0] != askedHead {
			t.Errorf("owner_go heads = %v, want one for %s", got, askedHead)
		}
		if n := len(e.openOf(t, taskID)); n != 0 {
			t.Errorf("open questions = %d, want none after Go", n)
		}
	})
	t.Run("MG-34_go_for_an_old_head_is_refused_and_records_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.gatedAt(t, movedHead)
		_, err := e.svc.Answer(context.Background(), taskID, "1", Ref{})
		if !errors.Is(err, ErrHeadMoved) || !errors.Is(err, ErrNotReady) {
			t.Fatalf("Answer = %v, want ErrHeadMoved and ErrNotReady", err)
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads = %v, want none for a moved head", got)
		}
		if n := len(e.openOf(t, taskID)); n != 1 {
			t.Errorf("open questions = %d, want the gated question still open", n)
		}
	})
	t.Run("CF-7_a_go_on_a_PR_that_left_ready_for_go_for_a_conflict_is_refused_with_the_reason", func(t *testing.T) {
		e := newEnv(t)
		e.gatedAt(t, askedHead)
		v := model.GateVerdict{State: model.VerdictPending, PR: 7, Head: askedHead, Reason: model.ReasonConflict,
			BaseConflict: true}
		detail, attrs, err := v.Record()
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: proj, TaskID: taskID,
				Detail: detail, Attrs: attrs})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, answered := e.svc.Answer(context.Background(), taskID, "1", Ref{})
		for _, err := range []error{e.svc.Go(context.Background(), taskID), answered} {
			if !errors.Is(err, ErrNotReady) || !strings.Contains(err.Error(), "conflicts with its base") {
				t.Errorf("go = %v, want ErrNotReady naming the conflict", err)
			}
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads = %v, want none", got)
		}
	})
	for name, v := range map[string]model.GateVerdict{
		"an_owner_path":        {State: model.VerdictGreen, Ready: true, PR: goPR, Head: askedHead, Reason: model.ReasonGuardedPath},
		"a_green_not_ready":    {State: model.VerdictGreen, PR: goPR, Head: askedHead},
		"a_red_head":           {State: model.VerdictRed, PR: goPR, Head: askedHead, Reason: model.ReasonCIRed},
		"a_verdict_of_no_head": {State: model.VerdictGreen, Ready: true, PR: goPR},
	} {
		t.Run("OA-107_the_Go_answer_is_refused_for_"+name, func(t *testing.T) {
			e := newEnv(t)
			e.gatedAt(t, askedHead)
			e.verdict(t, v)
			_, err := e.svc.Answer(context.Background(), taskID, "1", Ref{})
			if !errors.Is(err, ErrConfirmSession) || !strings.Contains(err.Error(), "fanin go "+string(taskID)) {
				t.Fatalf("Answer = %v, want ErrConfirmSession naming fanin go", err)
			}
			if got := e.goHeads(t); len(got) != 0 {
				t.Errorf("owner_go heads = %v, want none", got)
			}
			if n := len(e.openOf(t, taskID)); n != 1 {
				t.Errorf("open questions = %d, want the gated question still open", n)
			}
			if err := e.svc.Approve(context.Background(), e.goOn(t).ID, model.ConfirmBySession); err != nil {
				t.Fatalf("Approve by the session: %v", err)
			}
			if got := e.goHeads(t); len(got) != 1 || got[0] != askedHead {
				t.Errorf("owner_go heads = %v, want one for %s", got, askedHead)
			}
		})
	}
	t.Run("MG-34_leave_it_stays_an_acknowledgement", func(t *testing.T) {
		e := newEnv(t)
		e.gatedAt(t, movedHead)
		if _, err := e.svc.Answer(context.Background(), taskID, "2", Ref{}); err != nil {
			t.Fatal(err)
		}
		if got := e.goHeads(t); len(got) != 0 {
			t.Errorf("owner_go heads = %v, want none for Leave it", got)
		}
	})
}
