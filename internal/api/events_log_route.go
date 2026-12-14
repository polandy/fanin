package api

import (
	"net/http"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func init() { RegisterBuiltin(registerEventLog) }

// registerEventLog adds GET /api/v1/events/log, the non-streaming page of the event log (SCENARIOS AC-29).
func registerEventLog(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/events/log", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			bad := func(err error) { WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error()) }
			after, err := afterSeq(q.Get(keyAfter))
			if err != nil {
				bad(err)
				return
			}
			limit, notice, err := clampLimit(q.Get(paramLimit), wire.EventLogSize, wire.EventLogMax)
			if err != nil {
				bad(err)
				return
			}
			typ, err := eventType(q.Get(keyType))
			if err != nil {
				bad(err)
				return
			}
			if err := s.projectFilter(q.Get(keyProject)); err != nil {
				bad(err)
				return
			}
			task := q.Get(keyTask)
			if msg := checkTaskIDOptional(model.TaskID(task)); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "parameter task: "+msg)
				return
			}
			evs, err := s.Source().EventsFiltered(r.Context(), store.EventsQuery{After: after, Type: typ,
				Task: model.TaskID(task), Project: q.Get(keyProject), Limit: limit + 1})
			if err != nil {
				writeReadError(s, w, r, "event log", err)
				return
			}
			out := wire.EventLog{Events: make([]wire.Event, 0, min(len(evs), limit)), Limit: limit, Notice: notice}
			if len(evs) > limit {
				evs = evs[:limit]
				out.NextCursor = strconv.FormatInt(evs[limit-1].Seq, 10)
			}
			for _, ev := range evs {
				out.Events = append(out.Events, eventDTO(ev))
			}
			WriteJSON(w, http.StatusOK, out)
		})
	}})
}
