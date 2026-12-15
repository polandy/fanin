package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// jsonAccept asks GET /tasks/{id}/events for its JSON page.
var jsonAccept = map[string]string{"Accept": contentTypeJSON}

// endTasks creates n tasks of project that end in state to, one clock second apart; every third pair shares a second.
func endTasks(t *testing.T, e *env, project, prefix string, n int, to model.TaskState) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := range n {
		if i%3 != 1 {
			e.clk.Advance(time.Second)
		}
		id := fmt.Sprintf("%s%03d", prefix, i)
		ids = append(ids, id)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: project, Prompt: "p " + id,
				Shape: model.ShapePR}); err != nil {
				return err
			}
			path := []model.TaskState{to}
			if to == model.TaskDone {
				path = []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone}
			}
			for _, st := range path {
				if err := tx.SetTaskState(ctx, model.TaskID(id), st, ""); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return ids
}

// pageAll follows next_cursor from the first page and returns every id in the order served.
func pageAll(t *testing.T, c *client.Client, state, project string, limit int) []string {
	t.Helper()
	var ids []string
	cursor := ""
	for range 1000 {
		p, err := c.TaskHistory(context.Background(), client.TaskHistoryQuery{State: state, Project: project,
			Limit: limit, Cursor: cursor})
		if err != nil {
			t.Fatalf("TaskHistory(cursor %q): %v", cursor, err)
		}
		for _, tk := range p.Tasks {
			ids = append(ids, tk.ID)
		}
		if p.NextCursor == "" {
			return ids
		}
		cursor = p.NextCursor
	}
	t.Fatal("TaskHistory never ended its pages")
	return nil
}

func reversed(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

// TestAC13TaskHistoryPagesNewestFirst: GET /tasks?state= pages the ended tasks newest first, each exactly once
// (SCENARIOS AC-13).
func TestAC13TaskHistoryPagesNewestFirst(t *testing.T) {
	e := newEnv(t)
	done := endTasks(t, e, projAlpha, "d", 120, model.TaskDone)
	endTasks(t, e, projBeta, "b", 4, model.TaskDone)
	canceled := endTasks(t, e, projAlpha, "c", 3, model.TaskCanceled)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "open1", Project: projAlpha, Prompt: "p", Shape: model.ShapePR})
	})
	c := client.New(e.srv.URL, ownerToken, nil)

	t.Run("AC-13_every_row_exactly_once", func(t *testing.T) {
		for _, limit := range []int{1, 7, 50, 0} {
			got := pageAll(t, c, string(model.TaskDone), projAlpha, limit)
			if diff := cmp.Diff(reversed(done), got); diff != "" {
				t.Errorf("limit %d: ids (-want +got):\n%s", limit, diff)
			}
		}
	})
	t.Run("AC-13_default_limit_and_next_cursor", func(t *testing.T) {
		p, err := c.TaskHistory(context.Background(), client.TaskHistoryQuery{State: string(model.TaskDone)})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Tasks) != wire.ListPageSize || p.Limit != wire.ListPageSize || p.NextCursor == "" || p.Notice != "" {
			t.Errorf("first page = %d tasks, limit %d, next %q, notice %q; want %d, a cursor and no notice",
				len(p.Tasks), p.Limit, p.NextCursor, p.Notice, wire.ListPageSize)
		}
		if p.Tasks[0].Project != projBeta {
			t.Errorf("newest = %s of %s, want a beta task first", p.Tasks[0].ID, p.Tasks[0].Project)
		}
	})
	t.Run("AC-13_last_page_has_no_cursor", func(t *testing.T) {
		p, err := c.TaskHistory(context.Background(), client.TaskHistoryQuery{State: string(model.TaskCanceled), Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, tk := range p.Tasks {
			got = append(got, tk.ID)
		}
		if diff := cmp.Diff(reversed(canceled), got); diff != "" || p.NextCursor != "" {
			t.Errorf("canceled page next %q, ids (-want +got):\n%s", p.NextCursor, diff)
		}
	})
	t.Run("AC-13_failed_is_empty_not_null", func(t *testing.T) {
		resp := e.do(t, http.MethodGet, "/api/v1/tasks?state=failed", ownerToken, nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), `"tasks":[]`) {
			t.Errorf("failed history = %d %s, want 200 with tasks []", resp.StatusCode, resp.Body)
		}
	})
	t.Run("AC-13_without_state_lists_the_open_tasks", func(t *testing.T) {
		ts, err := c.Tasks(context.Background(), "")
		if err != nil || len(ts.Tasks) != 1 || ts.Tasks[0].ID != "open1" || ts.NextCursor != "" {
			t.Errorf("open tasks = %+v, %v; want open1 and no cursor", ts, err)
		}
	})
}

// TestAC14TaskEventsPageOldestFirst: GET /tasks/{id}/events as JSON pages the events oldest first, each exactly once,
// and GET /tasks/{id} carries the newest DetailEvents with events_next_cursor (SCENARIOS AC-14).
func TestAC14TaskEventsPageOldestFirst(t *testing.T) {
	e := newEnv(t)
	var verdicts int
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Prompt: "p", Shape: model.ShapePR}); err != nil {
			return err
		}
		// t1 now has a task_created event; fill to 120 with one gate verdict early on.
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "t1",
			Detail: structured(t, model.GateVerdict{Gate: "github", State: model.VerdictRed, Summary: "red"})}); err != nil {
			return err
		}
		verdicts++
		for i := range 200 {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "other",
				Detail: "noise " + strconv.Itoa(i)}); err != nil {
				return err
			}
		}
		return nil
	})
	all, err := e.st.Events(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		for i := len(all); i < 120; i++ {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "t1",
				Detail: "e" + strconv.Itoa(i)}); err != nil {
				return err
			}
		}
		return nil
	})
	if all, err = e.st.Events(context.Background(), "t1"); err != nil || len(all) != 120 {
		t.Fatalf("t1 has %d events, %v; want 120", len(all), err)
	}
	var want []int64
	for _, ev := range all {
		want = append(want, ev.Seq)
	}
	c := client.New(e.srv.URL, ownerToken, nil)

	t.Run("AC-14_paging_through_120_events_returns_each_once", func(t *testing.T) {
		for _, limit := range []int{1, 7, 50, 0, wire.ListPageMax} {
			var got []int64
			cursor := ""
			for range 200 {
				p, err := c.TaskEvents(context.Background(), "t1", limit, cursor)
				if err != nil {
					t.Fatalf("TaskEvents(limit %d, cursor %q): %v", limit, cursor, err)
				}
				for _, ev := range p.Events {
					got = append(got, ev.Seq)
				}
				if cursor = p.NextCursor; cursor == "" {
					break
				}
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("limit %d: seqs (-want +got):\n%s", limit, diff)
			}
		}
	})
	t.Run("AC-14_detail_holds_the_newest_events_and_every_verdict", func(t *testing.T) {
		d, err := c.Task(context.Background(), "t1")
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, ev := range d.Events {
			got = append(got, ev.Seq)
		}
		if diff := cmp.Diff(want[len(want)-wire.DetailEvents:], got); diff != "" {
			t.Errorf("detail events (-want +got):\n%s", diff)
		}
		if !d.EventsTruncated || d.EventsNextCursor == "" || len(d.Verdicts) != verdicts {
			t.Errorf("detail truncated %v, next %q, %d verdicts; want true, a cursor, %d", d.EventsTruncated,
				d.EventsNextCursor, len(d.Verdicts), verdicts)
		}
		next, err := c.TaskEvents(context.Background(), "t1", 0, d.EventsNextCursor)
		if err != nil || len(next.Events) != 0 || next.NextCursor != "" {
			t.Errorf("events after the detail = %+v, %v; want none yet", next, err)
		}
	})
	t.Run("AC-14_short_detail_is_whole", func(t *testing.T) {
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t2", Project: projAlpha, Prompt: "p", Shape: model.ShapePR})
		})
		d, err := c.Task(context.Background(), "t2")
		if err != nil || len(d.Events) == 0 || d.EventsTruncated {
			t.Errorf("t2 detail = %d events, truncated %v, %v; want all, not truncated", len(d.Events), d.EventsTruncated, err)
		}
	})
	t.Run("AC-14_without_json_accept_it_stays_a_stream", func(t *testing.T) {
		resp := e.do(t, http.MethodGet, "/api/v1/tasks/nope%20x/events", ownerToken, jsonAccept)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("bad id as JSON = %d, want 400", resp.StatusCode)
		}
		resp = e.do(t, http.MethodGet, "/api/v1/tasks/nope/events", ownerToken, jsonAccept)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("unknown task as JSON = %d %s, want 404", resp.StatusCode, resp.Body)
		}
	})
}

// TestAC15PageParametersAreChecked: a malformed cursor, limit or state is a 400 naming the parameter; a limit over
// the maximum is clamped and said in the answer (SCENARIOS AC-15).
func TestAC15PageParametersAreChecked(t *testing.T) {
	e := newEnv(t)
	endTasks(t, e, projAlpha, "d", 3, model.TaskDone)
	evCursor := e.firstEventsCursor(t)
	taskCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"k":"t","f":1,"id":"d000"}`))
	tests := []struct {
		name, path, param string
	}{
		{"cursor not base64", "/api/v1/tasks?state=done&cursor=%25%25", paramCursor},
		{"cursor not json", "/api/v1/tasks?state=done&cursor=" + base64.RawURLEncoding.EncodeToString([]byte("x")), paramCursor},
		{"event cursor on tasks", "/api/v1/tasks?state=done&cursor=" + evCursor, paramCursor},
		{"task cursor on events", "/api/v1/tasks/d000/events?cursor=" + taskCursor, paramCursor},
		{"events cursor garbage", "/api/v1/tasks/d000/events?cursor=!!", paramCursor},
		{"limit not a number", "/api/v1/tasks?state=done&limit=x", paramLimit},
		{"limit zero", "/api/v1/tasks?state=done&limit=0", paramLimit},
		{"events limit negative", "/api/v1/tasks/d000/events?limit=-1", paramLimit},
		{"open state", "/api/v1/tasks?state=queued", "state"},
		{"cursor without state", "/api/v1/tasks?cursor=x", "state"},
	}
	for _, tt := range tests {
		t.Run("AC-15_"+tt.name, func(t *testing.T) {
			resp := e.do(t, http.MethodGet, tt.path, ownerToken, jsonAccept)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", resp.StatusCode, resp.Body)
			}
			if got := decodeError(t, resp); got.Code != wire.CodeBadRequest || !strings.Contains(got.Message, tt.param) {
				t.Errorf("error = %+v, want bad_request naming %q", got, tt.param)
			}
		})
	}
	t.Run("AC-15_limit_over_max_is_clamped_and_said", func(t *testing.T) {
		c := client.New(e.srv.URL, ownerToken, nil)
		p, err := c.TaskHistory(context.Background(), client.TaskHistoryQuery{State: string(model.TaskDone), Limit: wire.ListPageMax + 1})
		if err != nil || p.Limit != wire.ListPageMax || !strings.Contains(p.Notice, strconv.Itoa(wire.ListPageMax)) || len(p.Tasks) != 3 {
			t.Errorf("history over max = limit %d, notice %q, %d tasks, %v; want %d said in the notice", p.Limit, p.Notice,
				len(p.Tasks), err, wire.ListPageMax)
		}
		ev, err := c.TaskEvents(context.Background(), "d000", 5000, "")
		if err != nil || ev.Limit != wire.ListPageMax || !strings.Contains(ev.Notice, strconv.Itoa(wire.ListPageMax)) {
			t.Errorf("events over max = limit %d, notice %q, %v; want %d said in the notice", ev.Limit, ev.Notice, err,
				wire.ListPageMax)
		}
	})
}

// firstEventsCursor returns the next_cursor of a one-event page of d000.
func (e *env) firstEventsCursor(t *testing.T) string {
	t.Helper()
	p, err := client.New(e.srv.URL, ownerToken, nil).TaskEvents(context.Background(), "d000", 1, "")
	if err != nil || p.NextCursor == "" {
		t.Fatalf("TaskEvents(d000): %+v, %v; want a next cursor", p, err)
	}
	return url.QueryEscape(p.NextCursor)
}

// pageFailingReads fails the paged reads with errStore.
type pageFailingReads struct{ *store.Store }

func (pageFailingReads) EndedTasks(context.Context, store.EndedTasksQuery) ([]model.Task, error) {
	return nil, errStore
}

func (pageFailingReads) TaskEventsAfter(context.Context, model.TaskID, int64, int) ([]model.Event, error) {
	return nil, errStore
}

// TestAC16PagedReadsFailClosed: an unreadable store answers 500 on both paged reads, never a short page (SCENARIOS AC-16).
func TestAC16PagedReadsFailClosed(t *testing.T) {
	e := newEnv(t)
	endTasks(t, e, projAlpha, "d", 1, model.TaskDone)
	c := serveSource(t, pageFailingReads{Store: e.st})
	reads := map[string]func() error{
		"history": func() error {
			_, err := c.TaskHistory(context.Background(), client.TaskHistoryQuery{State: string(model.TaskDone)})
			return err
		},
		"task_events": func() error {
			_, err := c.TaskEvents(context.Background(), "d000", 0, "")
			return err
		},
	}
	for name, read := range reads {
		t.Run("AC-16_"+name, func(t *testing.T) {
			var apiErr *client.Error
			if err := read(); !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError ||
				apiErr.Code != wire.CodeInternal {
				t.Errorf("%s on a broken store: %v, want a 500 internal", name, err)
			}
		})
	}
}

// TestAC14EventPageIsJSON: the JSON page carries limit and events and never null (SCENARIOS AC-14).
func TestAC14EventPageIsJSON(t *testing.T) {
	e := newEnv(t)
	endTasks(t, e, projAlpha, "d", 1, model.TaskDone)
	resp := e.do(t, http.MethodGet, "/api/v1/tasks/d000/events?limit=2", ownerToken, jsonAccept)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("AC-14 JSON page = %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var p wire.TaskEvents
	if err := json.Unmarshal(resp.Body, &p); err != nil || p.Limit != 2 || len(p.Events) != 2 || p.NextCursor == "" {
		t.Errorf("AC-14 page = %+v, %v; want 2 events, limit 2 and a cursor", p, err)
	}
}
