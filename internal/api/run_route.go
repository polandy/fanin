package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func init() { RegisterBuiltin(registerRunRead) }

// registerRunRead adds GET /api/v1/runs/{id}; the answer is a wire.Run, which has no report token (SCENARIOS AC-25).
func registerRunRead(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/runs/{id}", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "run id: "+msg)
				return
			}
			ctx, src := r.Context(), s.Source()
			run, err := src.Run(ctx, model.RunID(id))
			if errors.Is(err, store.ErrNotFound) {
				WriteError(w, http.StatusNotFound, wire.CodeNotFound,
					fmt.Sprintf("no run %q; GET /api/v1/tasks/<id>/runs lists a task's runs", id))
				return
			} else if err != nil {
				writeReadError(s, w, r, "run", err)
				return
			}
			t, err := src.Task(ctx, run.TaskID)
			if err != nil {
				writeReadError(s, w, r, "run", err)
				return
			}
			WriteJSON(w, http.StatusOK, runDTO(run, t, s.cfg.Kinds))
		})
	}})
}
