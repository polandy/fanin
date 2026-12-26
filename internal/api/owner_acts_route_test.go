package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	pathOwnerActs = "/api/v1/owner/acts"
	actsOwner     = "anna"
	changedT1     = "You changed the order: t1."
	failEvents    = "events"
)

// newActsEnv is a server with tasks t1 (with PR 7) and t2 (without one) of alpha.
func newActsEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "one", Shape: model.ShapePR,
			Branch: "feat/one", PR: 7}); err != nil {
			return err
		}
		return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Title: "two", Shape: model.ShapePR})
	})
	return e
}

// emit appends the events in order, each by the owner unless it names an actor.
func (e *env) emit(t *testing.T, evs ...model.Event) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for _, ev := range evs {
			if ev.Project == "" {
				ev.Project = projAlpha
			}
			if ev.Actor == "" {
				ev.Actor = actsOwner
			}
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *env) acts(t *testing.T, query string) wire.OwnerActs {
	t.Helper()
	var got wire.OwnerActs
	if r := e.get(t, pathOwnerActs+query, &got, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", r.StatusCode, r.Body)
	}
	return got
}

func actTexts(a wire.OwnerActs) []string {
	return ids(a.Acts, func(x wire.OwnerAct) string { return x.Text })
}

// closeCancel stores a cancel confirmation of t1 and closes it with status and why, as actor.
func (e *env) closeCancel(t *testing.T, actor string, status model.ConfirmStatus, why string) {
	t.Helper()
	ctx := model.WithActor(context.Background(), actor)
	if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		c, err := tx.AddConfirmation(ctx, model.Confirmation{Action: model.ConfirmCancel, Task: "t1"})
		if err != nil {
			return err
		}
		return tx.CloseConfirmation(ctx, c.ID, status, why)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUT14OwnerActSentences(t *testing.T) {
	answered := func(by model.Answerer, detail string) model.Event {
		return model.Event{Type: model.EventQuestionAnswered, TaskID: "t1", Detail: detail,
			Attrs: model.Attrs{model.AttrAnsweredBy: string(by)}}
	}
	on := func(typ model.EventType, task model.TaskID) model.Event { return model.Event{Type: typ, TaskID: task} }
	long := strings.Repeat("ä", 61)
	for _, tc := range []struct {
		name string
		ev   model.Event
		want string
	}{
		{"go", on(model.EventOwnerGo, "t1"), "You approved the merge of alpha #7."},
		{"go without a PR", on(model.EventOwnerGo, "t2"), "You approved the merge of t2."},
		{"cancelled", on(model.EventTaskCancelled, "t1"), "You cancelled t1."},
		{"answered", answered(model.AnswererOwner, "owner answer for t1: yes: go"), `You answered "yes: go" for t1.`},
		{"long answer", answered(model.AnswererOwner, "owner answer for r1: "+long),
			`You answered "` + strings.Repeat("ä", 60) + `" for t1.`},
		{"pause", model.Event{Type: model.EventProjectPaused}, "You paused alpha."},
		{"resumed project", model.Event{Type: model.EventProjectResumed}, "You resumed alpha."},
		{"hold lifted", model.Event{Type: model.EventHoldLifted}, "You lifted the merge stop of alpha."},
		{"resumed task", on(model.EventTaskResumed, "t1"), "You resumed t1."},
		{"released", on(model.EventTaskReleased, "t1"), "You released t1."},
		{"repaired", model.Event{Type: model.EventDriven, TaskID: "t1",
			Attrs: model.Attrs{model.AttrDriver: string(model.DriverRepair)}}, "You repaired t1."},
		{"moved", on(model.EventTaskMoved, "t1"), changedT1},
		{"prioritized", on(model.EventTaskPrioritized, "t1"), changedT1},
		{"expedited", on(model.EventTaskExpedited, "t1"), changedT1},
	} {
		t.Run("UT-14 one act per listed event type with its sentence: "+tc.name, func(t *testing.T) {
			e := newActsEnv(t)
			e.emit(t, tc.ev)
			want := []wire.OwnerAct{{At: t0, Text: tc.want, Task: string(tc.ev.TaskID), Project: projAlpha}}
			if d := cmp.Diff(want, e.acts(t, "").Acts); d != "" {
				t.Errorf("acts (-want +got):\n%s", d)
			}
		})
	}
}

func TestUT14OwnerActs(t *testing.T) {
	ctx := context.Background()
	t.Run("UT-14 a denial by the confirm credential is an act, a cancel by the queue token is not", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		c, err := e.owner().RequestCancel(ctx, "t1", "", "", false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.confirm().Deny(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
		g, err := e.owner().RequestGo(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.confirm().Deny(ctx, g.ID); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: projAlpha, TaskID: "t1",
				Actor: model.ActorQueue})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		got, err := e.owner().OwnerActs(ctx, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"You denied the merge of t1.", "You denied the cancel of t1."}
		if d := cmp.Diff(want, actTexts(got)); d != "" {
			t.Errorf("acts (-want +got):\n%s", d)
		}
	})
	t.Run("UT-14 a stale close is no act", func(t *testing.T) {
		e := newActsEnv(t)
		e.closeCancel(t, model.ActorConfirm, model.ConfirmDenied, "denied")
		e.closeCancel(t, model.ActorConfirm, model.ConfirmDenied, "the task changed before the approval: x")
		e.closeCancel(t, model.ActorConfirm, model.ConfirmExpired, "expired before the approval")
		e.closeCancel(t, model.ActorConfirm, model.ConfirmApproved, "approved")
		if d := cmp.Diff([]string{"You denied the cancel of t1."}, actTexts(e.acts(t, ""))); d != "" {
			t.Errorf("acts (-want +got):\n%s", d)
		}
	})
	t.Run("UT-14 a repair is one act, not two", func(t *testing.T) {
		e := newActsEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskPaused, ""); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: projAlpha, TaskID: "t1",
				Attrs: model.Attrs{model.AttrTaskState: string(model.TaskPaused),
					model.AttrRepair: string(model.RepairResume)}})
			return err
		})
		by := model.WithActor(ctx, actsOwner)
		if _, err := owner.New(e.st, &recordingDeliverer{}, nil).RepairUndriven(by, "t1"); err != nil {
			t.Fatal(err)
		}
		// The bare prefix is the other detail form of a repair.
		e.emit(t, model.Event{Type: model.EventTaskResumed, TaskID: "t2", Detail: owner.RepairDetail + "resume"})
		if d := cmp.Diff([]string{"You repaired t1."}, actTexts(e.acts(t, ""))); d != "" {
			t.Errorf("acts (-want +got):\n%s", d)
		}
	})
	t.Run("UT-14 events without an actor, unlisted types and an inherited expedite are left out", func(t *testing.T) {
		e := newActsEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskReleased, Project: projAlpha, TaskID: "t2"})
			return err
		})
		e.emit(t,
			model.Event{Type: model.EventTaskReleased, TaskID: "t2", Actor: model.ActorFanind},
			model.Event{Type: model.EventProgress, TaskID: "t2"},
			model.Event{Type: model.EventQuestionAnswered, TaskID: "t2", Detail: "owner answer for t2: auto",
				Attrs: model.Attrs{model.AttrAnsweredBy: string(model.AnswererAuto)}},
			model.Event{Type: model.EventDriven, TaskID: "t2",
				Attrs: model.Attrs{model.AttrDriver: string(model.AllDriverKinds[0])}},
			model.Event{Type: model.EventTaskExpedited, TaskID: "t2",
				Attrs: model.Attrs{model.AttrInheritedFrom: "t1"}},
			model.Event{Type: model.EventTaskReleased, TaskID: "t1"})
		if d := cmp.Diff([]string{"You released t1."}, actTexts(e.acts(t, ""))); d != "" {
			t.Errorf("acts (-want +got):\n%s", d)
		}
	})
}

func TestUT14Paging(t *testing.T) {
	t.Run("UT-14 newest first, limit and next_before page through all acts once, skipped events between them", func(t *testing.T) {
		e := newActsEnv(t)
		var want []string
		for i := range 3 {
			task := model.TaskID("a" + strconv.Itoa(i))
			e.emit(t, model.Event{Type: model.EventTaskReleased, TaskID: task})
			want = append([]string{"You released " + string(task) + "."}, want...)
			// More skipped events than one store batch holds.
			skipped := make([]model.Event, 150)
			for j := range skipped {
				skipped[j] = model.Event{Type: model.EventTaskResumed, TaskID: "t1", Detail: owner.RepairDetail + "resume"}
			}
			e.emit(t, skipped...)
		}
		c := client.New(e.srv.URL, ownerToken, nil)
		var got []string
		var before int64
		for range 5 {
			page, err := c.OwnerActs(context.Background(), 1, before)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Acts) != 1 {
				t.Fatalf("page holds %d acts, want 1", len(page.Acts))
			}
			got = append(got, actTexts(page)...)
			if before = page.NextBefore; before == 0 {
				break
			}
		}
		if d := cmp.Diff(want, got); d != "" {
			t.Errorf("acts (-want +got):\n%s", d)
		}
		if all := e.acts(t, "?limit=3"); len(all.Acts) != 3 || all.NextBefore != 0 {
			t.Errorf("limit 3 = %d acts, next_before %d; want 3 and none", len(all.Acts), all.NextBefore)
		}
	})
	t.Run("UT-14 the default limit is 20", func(t *testing.T) {
		e := newActsEnv(t)
		for range 21 {
			e.emit(t, model.Event{Type: model.EventTaskReleased, TaskID: "t1"})
		}
		if got := e.acts(t, ""); len(got.Acts) != 20 || got.NextBefore == 0 {
			t.Errorf("got %d acts, next_before %d; want 20 and one", len(got.Acts), got.NextBefore)
		}
		if got := e.acts(t, "?limit=100"); len(got.Acts) != 21 {
			t.Errorf("limit 100 = %d acts, want 21", len(got.Acts))
		}
	})
	t.Run("UT-14 limit 0, 101 and before=x are 400", func(t *testing.T) {
		e := newActsEnv(t)
		for query, parts := range map[string][]string{
			"limit=0":   {paramLimit, "0", "100"},
			"limit=101": {paramLimit, "101", "100"},
			"limit=x":   {paramLimit, "x", "100"},
			"before=x":  {paramBefore, "x", ">= 0"},
			"before=-1": {paramBefore, "-1", ">= 0"},
		} {
			wantBad(t, e.get(t, pathOwnerActs+"?"+query, nil, nil), parts...)
		}
	})
	t.Run("UT-14 the queue token is 401", func(t *testing.T) {
		e := newConfirmEnv(t, confirmToken)
		for _, token := range []string{queueToken, liveRunToken, ""} {
			if r := doGet(t, e.url+pathOwnerActs, token); r != http.StatusUnauthorized {
				t.Errorf("token %q = %d, want 401", token, r)
			}
		}
		if r := doGet(t, e.url+pathOwnerActs, ownerToken); r != http.StatusOK {
			t.Errorf("owner token = %d, want 200", r)
		}
	})
}

func doGet(t *testing.T, url, token string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode
}

var errActsUnreadable = errors.New("acts unreadable")

// failingActs fails the one read failAt names.
type failingActs struct {
	*store.Store
	failAt string
}

func (f failingActs) OwnerActEvents(ctx context.Context, types []model.EventType, before int64, limit int) ([]model.Event, error) {
	if f.failAt == failEvents {
		return nil, errActsUnreadable
	}
	return f.Store.OwnerActEvents(ctx, types, before, limit)
}

func (f failingActs) TaskRef(ctx context.Context, id model.TaskID) (model.Task, error) {
	if f.failAt == keyTask {
		return model.Task{}, errActsUnreadable
	}
	return f.Store.TaskRef(ctx, id)
}

func TestUT14FailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, failAt string
		ev           model.Event
	}{
		{"the event read", failEvents, model.Event{Type: model.EventOwnerGo}},
		{"the task of a go", keyTask, model.Event{Type: model.EventOwnerGo}},
		{"a close without a status", "", model.Event{Type: model.EventConfirmationClosed, Detail: "cf-1"}},
		{"a close of an unknown confirmation", "", model.Event{Type: model.EventConfirmationClosed,
			Detail: "cf-99 denied: denied"}},
		{"an answer without its lead", "", model.Event{Type: model.EventQuestionAnswered, Detail: decisionYes,
			Attrs: model.Attrs{model.AttrAnsweredBy: string(model.AnswererOwner)}}},
	} {
		t.Run("UT-14 an unreadable event read is a 500: "+tc.name, func(t *testing.T) {
			e := newActsEnv(t)
			tc.ev.TaskID = "t1"
			e.emit(t, tc.ev)
			reg := NewRegistry()
			RegisterBuiltins(reg)
			h, err := New(Config{Source: failingActs{Store: e.st, failAt: tc.failAt}, OwnerToken: ownerToken,
				Clock: clock.NewManual(t0), Registry: reg, Projects: fixed(configured)})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, ownerGet(pathOwnerActs))
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), wire.CodeInternal) {
				t.Errorf("answer = %d %s, want a 500 internal", rec.Code, rec.Body)
			}
		})
	}
}
