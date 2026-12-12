package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verifyview"
)

// VerifyViews builds the verify read views (internal/verifyview).
type VerifyViews interface {
	Project(ctx context.Context, project string) (wire.VerifyProject, error)
	Task(ctx context.Context, id model.TaskID) (wire.VerifyTask, error)
	History(ctx context.Context, project, feature string, limit int) (wire.VerifyHistory, error)
	Summary(ctx context.Context, project string) (*wire.BoardVerify, error)
}

func init() { RegisterBuiltin(registerVerifyViews) }

// registerVerifyViews serves the verify read views: the feature map, a task's result and a feature's history.
func registerVerifyViews(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/projects/{p}/verify", Handler: func(s *Server) http.Handler {
		return viewHandler(s, func(ctx context.Context, v VerifyViews, req *http.Request) (any, error) {
			return v.Project(ctx, req.PathValue("p"))
		})
	}})
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/verify", Handler: func(s *Server) http.Handler {
		return viewHandler(s, func(ctx context.Context, v VerifyViews, req *http.Request) (any, error) {
			id := req.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				return nil, &badRequestError{msg: msg}
			}
			return v.Task(ctx, model.TaskID(id))
		})
	}})
	r.Add(Route{Pattern: "GET /api/v1/projects/{p}/verify/features/{name}/history", Handler: func(s *Server) http.Handler {
		return viewHandler(s, func(ctx context.Context, v VerifyViews, req *http.Request) (any, error) {
			limit, err := historyLimit(req.URL.Query().Get("limit"))
			if err != nil {
				return nil, err
			}
			return v.History(ctx, req.PathValue("p"), req.PathValue("name"), limit)
		})
	}})
}

type badRequestError struct{ msg string }

func (e *badRequestError) Error() string { return e.msg }

// historyLimit reads ?limit=N; empty means the default length.
func historyLimit(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > model.VerifyRunsMax {
		return 0, &badRequestError{msg: fmt.Sprintf("limit %q is not a history length; pass limit=<n> with 1 <= n <= %d", raw, model.VerifyRunsMax)}
	}
	return n, nil
}

// viewHandler answers a verify view: 404 for an unknown project, task or feature, 400 for a bad parameter, and 500
// for an unreadable git, skill or store, never an empty view.
func viewHandler(s *Server, build func(context.Context, VerifyViews, *http.Request) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.VerifyViews == nil {
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
				"fanind runs without the verify views; build api.Config with VerifyViews")
			return
		}
		out, err := build(r.Context(), s.cfg.VerifyViews, r)
		var bad *badRequestError
		switch {
		case errors.As(err, &bad):
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, bad.msg)
		case errors.Is(err, verifyview.ErrUnknownProject), errors.Is(err, verifyview.ErrNoTask), errors.Is(err, verifyview.ErrNoFeature):
			WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
		case err != nil:
			s.Logger().ErrorContext(r.Context(), "api: verify view", "path", r.URL.Path, "err", err)
			WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
		default:
			WriteJSON(w, http.StatusOK, out)
		}
	})
}

// boardVerify adds each project's verify summary to the board; an unreadable summary fails the snapshot.
func (s *Server) boardVerify(ctx context.Context, board []wire.BoardProject) error {
	if s.cfg.VerifyViews == nil {
		return nil
	}
	for i := range board {
		sum, err := s.cfg.VerifyViews.Summary(ctx, board[i].Project)
		if err != nil {
			return fmt.Errorf("api: verify summary of %s: %w", board[i].Project, err)
		}
		board[i].Verify = sum
	}
	return nil
}
