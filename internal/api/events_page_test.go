package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func seedTasks(t *testing.T, e *env, ids ...string) []model.Event {
	t.Helper()
	for _, id := range ids {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: projAlpha, Title: id, Shape: model.ShapePR})
		})
	}
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil || len(evs) != len(ids) {
		t.Fatalf("EventsAfter = %d events, %v; want %d", len(evs), err, len(ids))
	}
	return evs
}

// UI-R09: a replay longer than the page ends with a page event naming the next cursor, then the stream closes.
func TestUIR09ReplayIsPaged(t *testing.T) {
	e := newEnv(t)
	evs := seedTasks(t, e, "t1", "t2", "t3", "t4", "t5")
	stream := openStream(t, e, "/api/v1/events?after=0&limit=2")
	var got []sseEvent
	for ev := range stream {
		got = append(got, ev)
	}
	if len(got) != 3 || got[0].id != strconv.FormatInt(evs[0].Seq, 10) || got[1].id != strconv.FormatInt(evs[1].Seq, 10) {
		t.Fatalf("stream = %+v, want two events and a page event", got)
	}
	page := got[2]
	var body wire.EventPage
	if err := json.Unmarshal([]byte(page.data), &body); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	if page.event != wire.EventPageType || body.Next != evs[1].Seq || page.id != strconv.FormatInt(evs[1].Seq, 10) {
		t.Errorf("page = %+v %+v, want next %d and the same id", page, body, evs[1].Seq)
	}
}

// UI-R09: a page is a hard cap, but a replay that fits keeps the stream open for new events.
func TestUIR09ShortReplayStaysOpen(t *testing.T) {
	e := newEnv(t)
	evs := seedTasks(t, e, "t1", "t2")
	stream := openStream(t, e, "/api/v1/events?after=0&limit=3")
	for _, want := range evs {
		if ev := <-stream; ev.id != strconv.FormatInt(want.Seq, 10) {
			t.Fatalf("event id = %q, want %d", ev.id, want.Seq)
		}
	}
	seedMore := func() {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t3", Project: projAlpha, Title: "t3", Shape: model.ShapePR})
		})
	}
	seedMore()
	if ev := <-stream; ev.event != string(model.EventTaskCreated) {
		t.Errorf("event = %+v, want the live task_created after the replay", ev)
	}
}

// UI-R09: the Last-Event-ID of a reconnect resumes the next page.
func TestUIR09NextPageResumes(t *testing.T) {
	e := newEnv(t)
	evs := seedTasks(t, e, "t1", "t2", "t3")
	stream := openStream(t, e, "/api/v1/events?after="+strconv.FormatInt(evs[1].Seq, 10)+"&limit=2")
	if ev := <-stream; ev.id != strconv.FormatInt(evs[2].Seq, 10) {
		t.Errorf("first event id = %q, want %d", ev.id, evs[2].Seq)
	}
}

func TestUIR09BadLimitIsRefused(t *testing.T) {
	e := newEnv(t)
	for _, limit := range []string{"0", "-1", "abc"} {
		resp := e.do(t, http.MethodGet, "/api/v1/events?limit="+limit, ownerToken, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("limit=%s: status = %d, want 400", limit, resp.StatusCode)
		}
	}
}

func TestUIR09LimitAboveTheMaximumIsClamped(t *testing.T) {
	got, err := pageLimit("1000000")
	if err != nil || got != wire.EventPageMax {
		t.Errorf("pageLimit(1000000) = %d, %v; want %d", got, err, wire.EventPageMax)
	}
	if got, err := pageLimit(""); err != nil || got != wire.EventPageSize {
		t.Errorf("pageLimit(\"\") = %d, %v; want the default %d", got, err, wire.EventPageSize)
	}
}
