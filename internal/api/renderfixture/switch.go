package renderfixture

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// NextAnswerPath arms the error switch: POST it with ?answer=stale|409|503&client=<id> and the next owner command that
// carries ClientHeader <id> gets that answer.
const NextAnswerPath = "/_fixture/next-answer"

// ClientHeader names the client a request comes from; an armed answer goes only to a command that carries its client.
const ClientHeader = "X-Fixture-Client"

// ClientParam is the NextAnswerPath query key of the client whose next command is answered.
const ClientParam = "client"

// EventTypesPath answers GET with every event type of model.AllEventTypes as a JSON array.
const EventTypesPath = "/_fixture/event-types"

const apiPrefix = "/api/v1/"

// forced is an error answer the switch sends in place of the real one.
type forced struct {
	status  int
	code    string
	message string
}

var forcedAnswers = map[string]forced{
	"stale": {http.StatusConflict, wire.CodeStale, "the question is no longer open; read it again"},
	"409":   {http.StatusConflict, wire.CodeConflict, "the task cannot take this command now"},
	"503":   {http.StatusServiceUnavailable, wire.CodeBusy, "the daemon is busy; retry later"},
}

// errorSwitch answers a client's next POST under /api/v1/ with the error armed for it and passes everything else to next.
type errorSwitch struct {
	next  http.Handler
	mu    sync.Mutex
	armed map[string]forced
}

// take returns the answer armed for client and disarms it.
func (s *errorSwitch) take(client string) (forced, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.armed[client]
	delete(s.armed, client)
	return f, ok
}

func (s *errorSwitch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == NextAnswerPath && r.Method == http.MethodPost:
		answer := r.URL.Query().Get("answer")
		f, ok := forcedAnswers[answer]
		if !ok {
			api.WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "answer "+answer+" is unknown; use stale, 409 or 503")
			return
		}
		client := r.URL.Query().Get(ClientParam)
		if client == "" {
			api.WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "no "+ClientParam+": name the client whose next command gets the answer")
			return
		}
		s.mu.Lock()
		if s.armed == nil {
			s.armed = make(map[string]forced)
		}
		s.armed[client] = f
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == EventTypesPath && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(model.AllEventTypes); err != nil {
			slog.ErrorContext(r.Context(), "fixture: event types", "err", err)
		}
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, apiPrefix):
		f, ok := s.take(r.Header.Get(ClientHeader))
		if !ok {
			s.next.ServeHTTP(w, r)
			return
		}
		api.WriteError(w, f.status, f.code, f.message)
	default:
		s.next.ServeHTTP(w, r)
	}
}
