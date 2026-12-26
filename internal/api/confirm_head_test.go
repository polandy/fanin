package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	headSeen  = "aaaaaaa1111111111111111111111111111111111"
	headMoved = "bbbbbbb2222222222222222222222222222222222"
)

// readyVerdict records a green ready verdict of PR 7 at head with reason on t1.
func readyVerdict(ctx context.Context, tx *store.Tx, head string, reason model.GateReason) error {
	v := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: 7, Head: head, Reason: reason,
		Summary: "waits for your go"}
	detail, attrs, err := v.Record()
	if err != nil {
		return err
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "t1",
		Detail: detail, Attrs: attrs})
	return err
}

func (e *confirmEnv) write(t *testing.T, f func(context.Context, *store.Tx) error) {
	t.Helper()
	if err := e.st.Transition(context.Background(), f); err != nil {
		t.Fatal(err)
	}
}

// approveBy approves id with the confirm token, or with the confirm session's cookie when session is set.
func (e *confirmEnv) approveBy(t *testing.T, id string, session bool) reply {
	t.Helper()
	path := "/api/v1/confirmations/" + id + "/approve"
	if !session {
		return e.send(t, path, confirmToken, "{}", "")
	}
	_, cookie := e.unlock(t, confirmToken)
	if cookie == nil {
		t.Fatal("no confirm cookie")
	}
	return e.send(t, path, "", "{}", secFetchSameOrigin, cookie)
}

func (e *confirmEnv) goCount(t *testing.T) int {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventOwnerGo {
			n++
		}
	}
	return n
}

// see SCENARIOS OA-106, OA-107
func TestOA106OA107ApproveRoutes(t *testing.T) {
	ctx := context.Background()
	for _, session := range []bool{false, true} {
		by := map[bool]string{false: "token", true: "session"}[session]
		t.Run("OA-106_go_on_the_seen_head_by_"+by, func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			c := e.requestGo(t)
			if r := e.approveBy(t, c.ID, session); r.StatusCode != http.StatusOK {
				t.Fatalf("approve = %d %s, want 200", r.StatusCode, r.Body)
			}
			if n := e.goCount(t); n != 1 {
				t.Errorf("owner_go events = %d, want 1", n)
			}
		})
		t.Run("OA-106_go_after_a_push_is_409_by_"+by, func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			c := e.requestGo(t)
			e.write(t, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetLoopState(ctx, store.LoopState{TaskID: "t1", GatedHead: headMoved})
			})
			r := e.approveBy(t, c.ID, session)
			if r.StatusCode != http.StatusConflict || !strings.Contains(string(r.Body), model.ShortHead(headMoved)) {
				t.Fatalf("approve after a push = %d %s, want 409 naming %s", r.StatusCode, r.Body, model.ShortHead(headMoved))
			}
			if n := e.goCount(t); n != 0 || e.state(t) != model.TaskGating {
				t.Errorf("owner_go events = %d, state %s; want none and gating", n, e.state(t))
			}
		})
		t.Run("OA-106_cancel_by_"+by, func(t *testing.T) {
			e := newConfirmEnv(t, confirmToken)
			c, err := e.owner().RequestCancel(ctx, "t1", "", "", false)
			if err != nil {
				t.Fatal(err)
			}
			if r := e.approveBy(t, c.ID, session); r.StatusCode != http.StatusOK {
				t.Fatalf("approve of the cancel = %d %s, want 200", r.StatusCode, r.Body)
			}
			if got := e.state(t); got != model.TaskCanceled {
				t.Errorf("state = %s, want canceled", got)
			}
		})
	}
	t.Run("OA-107_owner_path_go_refuses_the_token_and_takes_the_session", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.write(t, func(ctx context.Context, tx *store.Tx) error {
			return readyVerdict(ctx, tx, headSeen, model.ReasonGuardedPath)
		})
		c := e.requestGo(t)
		r := e.approveBy(t, c.ID, false)
		if r.StatusCode != http.StatusForbidden || !strings.Contains(string(r.Body), "session") {
			t.Fatalf("approve by the token = %d %s, want 403 naming the session", r.StatusCode, r.Body)
		}
		if n := e.goCount(t); n != 0 {
			t.Fatalf("owner_go events after the token = %d, want 0", n)
		}
		if r := e.approveBy(t, c.ID, true); r.StatusCode != http.StatusOK {
			t.Fatalf("approve by the session = %d %s, want 200", r.StatusCode, r.Body)
		}
		if n := e.goCount(t); n != 1 {
			t.Errorf("owner_go events = %d, want 1", n)
		}
	})
	t.Run("OA-107_the_Go_answer_of_an_owner_path_question_is_403", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		e.write(t, func(ctx context.Context, tx *store.Tx) error {
			return readyVerdict(ctx, tx, headSeen, model.ReasonGuardedPath)
		})
		if _, err := e.own.AskNote(ctx, model.OwnerQuestion{Cause: model.StopGuard, TaskID: "t1", Project: projAlpha,
			Kind: model.QuestionGated, Question: "PR #7 waits for your go", Head: headSeen,
			Options: []model.Option{{Label: model.GatedGo}, {Label: "Leave it"}}}); err != nil {
			t.Fatal(err)
		}
		r := e.send(t, "/api/v1/tasks/t1/answer", ownerToken, `{"answer":"1"}`, "")
		if r.StatusCode != http.StatusForbidden || !strings.Contains(string(r.Body), "session") {
			t.Fatalf("answer Go by the owner token = %d %s, want 403 naming the session", r.StatusCode, r.Body)
		}
		if n := e.goCount(t); n != 0 {
			t.Errorf("owner_go events = %d, want 0", n)
		}
	})
}
