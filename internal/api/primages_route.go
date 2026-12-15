package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/primages"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// MaxPRImagesBodyBytes caps a pr-images body: every image as base64 in JSON, plus room for the other fields.
const MaxPRImagesBodyBytes = faninmcp.MaxPRImages*(faninmcp.MaxPRImageBytes+2)/3*4 + MaxBodyBytes

// PRImager pushes the PR images of a run (internal/primages); it checks the run token.
type PRImager interface {
	Push(ctx context.Context, run model.RunID, token string, in faninmcp.PRImagesUpload) (faninmcp.PRImagesAnswer, error)
}

func init() { RegisterBuiltin(registerPRImages) }

// registerPRImages serves the worker's fanin_pr_images route (SCENARIOS AF-6 to AF-8).
func registerPRImages(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/runs/{id}/pr-images", Auth: AuthRun, MaxBody: MaxPRImagesBodyBytes,
		Handler: func(s *Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.cfg.PRImages == nil {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
						"fanind runs without the PR images service; build api.Config with PRImages")
					return
				}
				var in faninmcp.PRImagesUpload
				if err := decodeStrict(r.Body, &in); err != nil {
					writeReportError(s, w, r, &reportBodyError{err: err})
					return
				}
				res, err := s.cfg.PRImages.Push(r.Context(), model.RunID(r.PathValue("id")), bearer(r), in)
				switch {
				case errors.Is(err, faninmcp.ErrPRImage):
					WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				case errors.Is(err, primages.ErrNotOwn):
					WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
				case errors.Is(err, primages.ErrForge):
					WriteError(w, http.StatusServiceUnavailable, wire.CodeBusy, err.Error())
				case err != nil:
					writeReportError(s, w, r, err)
				default:
					WriteJSON(w, http.StatusOK, res)
				}
			})
		}})
}
