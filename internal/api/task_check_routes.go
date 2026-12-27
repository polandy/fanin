package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/intake"
)

func init() { RegisterBuiltin(registerTaskCheck) }

const noIntake = "fanind runs without intake; build api.Config with Intake"

func registerTaskCheck(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/tasks/check", Auth: AuthQueue, Handler: taskCheckHandler})
	r.Add(Route{Pattern: "GET /api/v1/projects/{p}/paths", Handler: projectPathsHandler})
}

// taskCheckHandler answers the intake dry run of a task request (SCENARIOS IN-24).
func taskCheckHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Intake == nil {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noIntake)
			return
		}
		var req wire.TaskRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeTaskError(s, w, r, err)
				return
			}
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
				"the body is no task request JSON; see docs/dev/spec/api.md: "+err.Error())
			return
		}
		in, err := intakeRequest(req)
		if err != nil {
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
			return
		}
		writeTaskCheck(s, w, r, in)
	})
}

// writeTaskCheck answers the dry run of in.
func writeTaskCheck(s *Server, w http.ResponseWriter, r *http.Request, in intake.TaskRequest) {
	c, err := s.cfg.Intake.Check(r.Context(), in)
	if err != nil {
		writeTaskError(s, w, r, err)
		return
	}
	ws := warningsDTO(c.Warnings)
	if ws == nil {
		ws = []wire.IntakeWarning{}
	}
	WriteJSON(w, http.StatusOK, wire.TaskCheck{Warnings: ws, Lane: c.Lane, Strict: c.Strict, WeakKind: c.Weak,
		Queues: c.Refusal(false) == nil})
}

// projectPathsHandler answers one directory of a project's repo tree (SCENARIOS IN-25).
func projectPathsHandler(s *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Intake == nil {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, noIntake)
			return
		}
		prefix := r.URL.Query().Get("prefix")
		list, err := s.cfg.Intake.Paths(r.Context(), r.PathValue("p"), prefix)
		if errors.Is(err, intake.ErrNoTree) {
			WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
			return
		}
		if err != nil {
			writeTaskError(s, w, r, err)
			return
		}
		out := wire.PathList{Prefix: prefix, Truncated: list.Truncated, Entries: make([]wire.PathEntry, len(list.Entries))}
		for i, e := range list.Entries {
			out.Entries[i] = wire.PathEntry{Path: e.Path, Dir: e.Dir, Files: e.Files}
		}
		WriteJSON(w, http.StatusOK, out)
	})
}
