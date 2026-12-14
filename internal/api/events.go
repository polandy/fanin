package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// KeepAliveEvery is how often an idle stream gets a heartbeat event, so proxies keep it open and clients see it live.
const KeepAliveEvery = 25 * time.Second

// eventBatch is how many events one store read returns.
const eventBatch = 100

// contentTypeSSE is the media type of the event stream.
const contentTypeSSE = "text/event-stream"

func init() { RegisterBuiltin(registerEvents) }

func registerEvents(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/events", Handler: func(s *Server) http.Handler {
		return s.stream(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			streamEvents(s, w, r, model.TaskID(r.URL.Query().Get("task")))
		}))
	}})
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/events", Handler: func(s *Server) http.Handler {
		stream := s.stream(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			streamEvents(s, w, r, model.TaskID(id))
		}))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if wantsJSON(r) {
				serveTaskEvents(s, w, r)
				return
			}
			stream.ServeHTTP(w, r)
		})
	}})
}

// cursor reads the resume point: the Last-Event-ID header of a reconnect, else ?after=N, else 0 (the whole log).
func cursor(r *http.Request) (int64, error) {
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("after")
	}
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("cursor %q is not an event number; pass after=<seq> with seq >= 0", raw)
	}
	return n, nil
}

// pageLimit reads ?limit=N, the events one replay sends before the page event: the default wire.EventPageSize,
// at most wire.EventPageMax.
func pageLimit(raw string) (int, error) {
	if raw == "" {
		return wire.EventPageSize, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("limit %q is not a page size; pass limit=<n> with n >= 1 (at most %d)", raw,
			wire.EventPageMax)
	}
	return min(n, wire.EventPageMax), nil
}

// streamEvents streams the log from the cursor; a non-empty task limits it to that task's events.
func streamEvents(s *Server, w http.ResponseWriter, r *http.Request, task model.TaskID) {
	if msg := checkTaskIDOptional(task); msg != "" {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
		return
	}
	last, err := cursor(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	limit, err := pageLimit(r.URL.Query().Get("limit"))
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "the connection cannot stream; serve the API over net/http")
		return
	}
	ctx, src := r.Context(), s.Source()
	read := func(after int64, n int) ([]model.Event, error) {
		if task == "" {
			return src.EventsAfter(ctx, after, n)
		}
		return src.TaskEventsAfter(ctx, task, after, n)
	}
	changed := src.Changed()
	keepAlive := s.Clock().After(KeepAliveEvery)
	w.Header().Set("Content-Type", contentTypeSSE)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set(headerAccelBuffering, "no")
	w.WriteHeader(http.StatusOK)
	if flush(w) != nil {
		return
	}
	for sent := 0; ; {
		events, err := read(last, min(eventBatch, limit-sent))
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.Logger().ErrorContext(ctx, "api: read events", "after", last, "err", err)
			return
		}
		for _, ev := range events {
			if err := writeEvent(w, ev); err != nil {
				return
			}
			last = ev.Seq
		}
		sent += len(events)
		if len(events) > 0 && flush(w) != nil {
			return
		}
		if sent == limit {
			more, err := read(last, 1)
			if err != nil {
				if ctx.Err() == nil {
					s.Logger().ErrorContext(ctx, "api: read events", "after", last, "err", err)
				}
				return
			}
			if len(more) > 0 {
				if writePage(w, last) == nil {
					_ = flush(w) // the stream ends either way
				}
				return
			}
			sent = 0
		}
		if len(events) == eventBatch {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
			changed = src.Changed()
		case <-keepAlive:
			if _, err := fmt.Fprint(w, heartbeatFrame); err != nil || flush(w) != nil {
				return
			}
			keepAlive = s.Clock().After(KeepAliveEvery)
		}
	}
}

// headerAccelBuffering tells a buffering reverse proxy (nginx) to pass the stream on at once (SCENARIOS AC-19).
const headerAccelBuffering = "X-Accel-Buffering"

// heartbeatFrame is the event an idle stream sends; EventSource sees it, the empty data line keeps old clients off it.
const heartbeatFrame = "event: " + wire.HeartbeatType + "\ndata:\n\n"

func writeEvent(w http.ResponseWriter, ev model.Event) error {
	data, err := json.Marshal(eventDTO(ev))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, data)
	if err != nil {
		return fmt.Errorf("write event %d: %w", ev.Seq, err)
	}
	return nil
}

// writePage ends a replay: the next cursor, and a retry hint so an EventSource reconnects at once.
func writePage(w http.ResponseWriter, next int64) error {
	data, err := json.Marshal(wire.EventPage{Next: next})
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "retry: 100\nid: %d\nevent: %s\ndata: %s\n\n", next, wire.EventPageType, data); err != nil {
		return fmt.Errorf("write page event %d: %w", next, err)
	}
	return nil
}

// flush sends the buffered stream; an error is a connection that stopped taking writes (SCENARIOS AC-12).
func flush(w http.ResponseWriter) error { return http.NewResponseController(w).Flush() }

// checkTaskIDOptional is checkTaskID for ?task=, where empty means every task.
func checkTaskIDOptional(task model.TaskID) string {
	if task == "" {
		return ""
	}
	return checkTaskID(string(task))
}
