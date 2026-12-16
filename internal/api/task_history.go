package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The query parameters of the paged reads (SCENARIOS AC-13 to AC-15).
const (
	paramState  = "state"
	paramLimit  = "limit"
	paramCursor = "cursor"
)

// The kinds a cursor carries, so a cursor of one listing is refused by the other.
const (
	cursorTasks  = "t"
	cursorEvents = "e"
)

// contentTypeJSON is the media type a client accepts to read the JSON event page instead of the stream.
const contentTypeJSON = "application/json"

// pageCursor is the decoded form of an opaque cursor: a task history position or an event sequence.
type pageCursor struct {
	Kind       string `json:"k"`
	FinishedAt int64  `json:"f,omitempty"`
	ID         string `json:"id,omitempty"`
	Seq        int64  `json:"s,omitempty"`
}

func encodeCursor(c pageCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		panic(fmt.Sprintf("api: encode cursor %+v: %v", c, err)) // a struct of strings and ints always encodes
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeCursor reads raw as a cursor of kind; "" is the first page.
func decodeCursor(raw, kind string) (pageCursor, bool, error) {
	if raw == "" {
		return pageCursor{}, false, nil
	}
	bad := func(why string) error {
		return fmt.Errorf("parameter %s %q is %s; pass the next_cursor of the previous page unchanged", paramCursor, raw, why)
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return pageCursor{}, false, bad("no base64")
	}
	var c pageCursor
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return pageCursor{}, false, bad("no cursor")
	}
	if c.Kind != kind {
		return pageCursor{}, false, bad("a cursor of another listing")
	}
	if c.Seq < 0 || (kind == cursorTasks && (c.ID == "" || c.FinishedAt <= 0)) {
		return pageCursor{}, false, bad("out of range")
	}
	return c, true, nil
}

// pageSize reads the limit parameter: wire.ListPageSize when absent, clamped to wire.ListPageMax with a notice.
func pageSize(raw string) (limit int, notice string, err error) {
	if raw == "" {
		return wire.ListPageSize, "", nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, "", fmt.Errorf("parameter %s %q is not a page size; pass %s=<n> with 1 <= n <= %d", paramLimit, raw,
			paramLimit, wire.ListPageMax)
	}
	if n > wire.ListPageMax {
		return wire.ListPageMax, fmt.Sprintf("%s %d is over the maximum %d; the page holds at most %d", paramLimit, n,
			wire.ListPageMax, wire.ListPageMax), nil
	}
	return n, "", nil
}

// endedState reads the state parameter of the history: done, failed or canceled.
func endedState(raw string) (model.TaskState, error) {
	st := model.TaskState(raw)
	if !store.Ended(st) {
		return "", fmt.Errorf("parameter %s %q is no ended state; pass %s=%s, %s or %s, or leave it out for the open tasks",
			paramState, raw, paramState, model.TaskDone, model.TaskFailed, model.TaskCanceled)
	}
	return st, nil
}

// serveTaskHistory answers GET /api/v1/tasks?state=: a page of ended tasks, newest first (SCENARIOS AC-13).
func serveTaskHistory(s *Server, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	st, err := endedState(q.Get(paramState))
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	limit, notice, err := pageSize(q.Get(paramLimit))
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	c, ok, err := decodeCursor(q.Get(paramCursor), cursorTasks)
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	query := store.EndedTasksQuery{State: st, Project: q.Get("project"), Limit: limit + 1}
	if ok {
		query.Before = &store.EndedKey{FinishedAt: time.Unix(0, c.FinishedAt).UTC(), ID: model.TaskID(c.ID)}
	}
	ts, err := s.Source().EndedTasks(r.Context(), query)
	if err != nil {
		writeReadError(s, w, r, "task history", err)
		return
	}
	out := wire.Tasks{Tasks: make([]wire.Task, 0, min(len(ts), limit)), Limit: limit, Notice: notice}
	if len(ts) > limit {
		ts = ts[:limit]
		last := ts[limit-1]
		out.NextCursor = encodeCursor(pageCursor{Kind: cursorTasks, FinishedAt: last.StateSince.UnixNano(), ID: string(last.ID)})
	}
	for _, t := range ts {
		dto := taskDTO(t)
		s.resolveAfter(r.Context(), t, &dto)
		if _, err := s.withVerdict(r.Context(), t, &dto); err != nil {
			writeReadError(s, w, r, "task history", err)
			return
		}
		out.Tasks = append(out.Tasks, dto)
	}
	WriteJSON(w, http.StatusOK, out)
}

// wantsJSON says the client asks for the JSON event page, not the stream.
func wantsJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, contentTypeJSON) && !strings.Contains(accept, contentTypeSSE)
}

// eventsCursor is the cursor that continues a task's event page after seq.
func eventsCursor(seq int64) string { return encodeCursor(pageCursor{Kind: cursorEvents, Seq: seq}) }

// serveTaskEvents answers GET /api/v1/tasks/{id}/events as JSON: a page of the task's events, oldest first (AC-14).
func serveTaskEvents(s *Server, w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if msg := checkTaskID(id); msg != "" {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
		return
	}
	q := r.URL.Query()
	limit, notice, err := pageSize(q.Get(paramLimit))
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	c, _, err := decodeCursor(q.Get(paramCursor), cursorEvents)
	if err == nil && q.Has(keyAfter) {
		if q.Has(paramCursor) {
			err = fmt.Errorf("parameters %s and %s are both set; pass one", keyAfter, paramCursor)
		} else {
			c.Seq, err = afterSeq(q.Get(keyAfter))
		}
	}
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	ctx, src := r.Context(), s.Source()
	if _, err := src.Task(ctx, model.TaskID(id)); errors.Is(err, store.ErrNotFound) {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, fmt.Sprintf("no task %q; GET /api/v1/tasks lists them", id))
		return
	} else if err != nil {
		writeReadError(s, w, r, "task events", err)
		return
	}
	evs, err := src.TaskEventsAfter(ctx, model.TaskID(id), c.Seq, limit+1)
	if err != nil {
		writeReadError(s, w, r, "task events", err)
		return
	}
	mark, _, err := src.PrunedEvents(ctx, model.TaskID(id))
	if err != nil {
		writeReadError(s, w, r, "task events", err)
		return
	}
	out := wire.TaskEvents{Events: make([]wire.Event, 0, min(len(evs), limit)), Limit: limit, Notice: notice}
	if c.Seq < mark.ThroughSeq {
		out.EventsPruned = mark.Events
	}
	if len(evs) > limit {
		evs = evs[:limit]
		out.NextCursor = eventsCursor(evs[limit-1].Seq)
	}
	for _, ev := range evs {
		out.Events = append(out.Events, eventDTO(ev))
	}
	WriteJSON(w, http.StatusOK, out)
}

// writeReadError answers 500 for a store read that failed; what names the read in the log.
func writeReadError(s *Server, w http.ResponseWriter, r *http.Request, what string, err error) {
	s.Logger().ErrorContext(r.Context(), "api: "+what, "path", r.URL.Path, "err", err)
	WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the store could not be read: "+err.Error())
}
