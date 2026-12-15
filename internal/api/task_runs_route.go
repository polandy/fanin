package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func init() { RegisterBuiltin(registerTaskRuns) }

// registerTaskRuns adds GET /api/v1/tasks/{id}/runs (SCENARIOS AC-24).
func registerTaskRuns(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/runs", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			ctx, src := r.Context(), s.Source()
			t, err := src.Task(ctx, model.TaskID(id))
			if errors.Is(err, store.ErrNotFound) {
				WriteError(w, http.StatusNotFound, wire.CodeNotFound, fmt.Sprintf("no task %q; GET /api/v1/tasks lists them", id))
				return
			} else if err != nil {
				writeReadError(s, w, r, "task runs", err)
				return
			}
			runs, err := src.Runs(ctx, model.TaskID(id))
			if err != nil {
				writeReadError(s, w, r, "task runs", err)
				return
			}
			out := wire.Runs{Runs: make([]wire.Run, 0, len(runs))}
			for _, run := range runs {
				out.Runs = append(out.Runs, runDTO(run, t, s.cfg.Kinds))
			}
			WriteJSON(w, http.StatusOK, out)
		})
	}})
}
