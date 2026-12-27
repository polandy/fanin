package main

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const backHead = "abc123"

// gatedQuestion puts a1 in gating at backHead, its dialog still open, and asks the gated question; it returns its id.
func gatedQuestion(t *testing.T, st *store.Store) string {
	t.Helper()
	ctx := context.Background()
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, "a1", model.TaskRunning, "dialog left"); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a1", model.TaskGating, "gated"); err != nil {
			return err
		}
		return tx.SetLoopState(ctx, store.LoopState{TaskID: "a1", GatedHead: backHead})
	}); err != nil {
		t.Fatal(err)
	}
	id, err := owner.New(st, &cliDeliverer{}, nil).AskNote(ctx, model.OwnerQuestion{Cause: model.StopGuard, TaskID: "a1",
		Project: projAlpha, Kind: model.QuestionGated, Question: "alpha: PR #7 is green and waits for your go", Head: backHead,
		Options: []model.Option{{Label: model.GatedGo}, {Label: "Leave it"}, {Label: model.GatedSendBack, FreeText: true}}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// sentBackEvents are the owner_sent_back events of a1.
func sentBackEvents(t *testing.T, st *store.Store) []model.Event {
	t.Helper()
	evs, err := st.TaskEventsOfType(context.Background(), "a1", model.EventOwnerSentBack)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// see SCENARIOS MG-51
func TestAnswerSendBack(t *testing.T) {
	t.Run("MG-51_answer_3_with_text_sends_the_PR_back", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		q := gatedQuestion(t, st)
		code, out, errOut := ownerRun(t, url, "answer", "a1", "--question", q, "3", "--text", "add the failure test")
		if code != cli.ExitOK || !strings.Contains(out, model.GatedSendBack) {
			t.Fatalf("exit %d, stdout %q, stderr %q; want the send back acknowledged", code, out, errOut)
		}
		evs := sentBackEvents(t, st)
		if len(evs) != 1 || evs[0].Detail != "add the failure test" || evs[0].Attrs[model.AttrHead] != backHead {
			t.Errorf("owner_sent_back = %+v, want one with the text for %s", evs, backHead)
		}
	})
	t.Run("MG-51_answer_3_without_text_is_refused_and_records_nothing", func(t *testing.T) {
		st, _, url := startOwnerDaemon(t)
		q := gatedQuestion(t, st)
		code, _, errOut := ownerRun(t, url, "answer", "a1", "--question", q, "3")
		if code != cli.ExitError || !strings.Contains(errOut, "takes text") || !strings.Contains(errOut, model.GatedSendBack) {
			t.Errorf("exit %d, stderr %q; want a refusal saying %q takes text", code, errOut, model.GatedSendBack)
		}
		if evs := sentBackEvents(t, st); len(evs) != 0 {
			t.Errorf("owner_sent_back = %+v, want none", evs)
		}
	})
}
