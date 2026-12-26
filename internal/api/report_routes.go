package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Details of the worker routes' Ack.
const (
	detailReported = "recorded"
	detailProgress = "noted"
	detailUsage    = "counted"
)

// Reports records worker reports (internal/report); it checks the run token.
type Reports interface {
	Report(ctx context.Context, run model.RunID, token string, res model.Result) error
	Progress(ctx context.Context, run model.RunID, token, text string) error
	Usage(ctx context.Context, run model.RunID, token string, u model.Usage) error
	Hook(ctx context.Context, run model.RunID, token string, h faninmcp.Hook) (faninmcp.HookAnswer, error)
}

func init() { RegisterBuiltin(registerReport) }

// reportBodyLimit gives the report route, the only one with attachments, its larger cap.
func reportBodyLimit(pattern string) int64 {
	if pattern == "POST /api/v1/runs/{id}/report" {
		return MaxReportBodyBytes
	}
	return 0
}

func registerReport(r *Registry) {
	answer := func(pattern string, fn func(s *Server, r *http.Request, token string) (any, error)) {
		r.Add(Route{Pattern: pattern, Auth: AuthRun, MaxBody: reportBodyLimit(pattern), Handler: func(s *Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.cfg.Reports == nil {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
						"fanind runs without the report service; build api.Config with Reports")
					return
				}
				out, err := fn(s, r, bearer(r))
				if err != nil {
					writeReportError(s, w, r, err)
					return
				}
				WriteJSON(w, http.StatusOK, out)
			})
		}})
	}
	worker := func(pattern string, fn func(s *Server, r *http.Request, token string) (wire.Ack, error)) {
		answer(pattern, func(s *Server, r *http.Request, token string) (any, error) {
			ack, err := fn(s, r, token)
			if ack.Status == "" {
				ack.Status = wire.StatusOK
			}
			return ack, err
		})
	}
	worker("POST /api/v1/runs/{id}/report", func(s *Server, r *http.Request, token string) (wire.Ack, error) {
		var in faninmcp.Report
		if err := decodeStrict(r.Body, &in); err != nil {
			return wire.Ack{}, &reportBodyError{err: err}
		}
		res, err := report.FromWire(in)
		if err != nil {
			return wire.Ack{}, err
		}
		err = s.cfg.Reports.Report(r.Context(), model.RunID(r.PathValue("id")), token, res)
		if errors.Is(err, report.ErrUnchanged) {
			return wire.Ack{Status: wire.StatusUnchanged, Detail: err.Error()}, nil
		}
		if err != nil {
			return wire.Ack{}, err
		}
		return wire.Ack{Detail: detailReported + " " + string(res.Kind)}, nil
	})
	worker("POST /api/v1/runs/{id}/progress", func(s *Server, r *http.Request, token string) (wire.Ack, error) {
		var in faninmcp.Progress
		if err := decodeStrict(r.Body, &in); err != nil {
			return wire.Ack{}, &reportBodyError{err: err}
		}
		return wire.Ack{Detail: detailProgress},
			s.cfg.Reports.Progress(r.Context(), model.RunID(r.PathValue("id")), token, in.Text)
	})
	worker("POST /api/v1/runs/{id}/usage", func(s *Server, r *http.Request, token string) (wire.Ack, error) {
		var in faninmcp.Usage
		if err := decodeStrict(r.Body, &in); err != nil {
			return wire.Ack{}, &reportBodyError{err: err}
		}
		return wire.Ack{Detail: detailUsage},
			s.cfg.Reports.Usage(r.Context(), model.RunID(r.PathValue("id")), token, report.UsageFromWire(in))
	})
	answer("POST /api/v1/runs/{id}/hook", func(s *Server, r *http.Request, token string) (any, error) {
		var in faninmcp.Hook
		if err := decodeStrict(r.Body, &in); err != nil {
			return nil, &reportBodyError{err: err}
		}
		return s.cfg.Reports.Hook(r.Context(), model.RunID(r.PathValue("id")), token, in)
	})
}

func bearer(r *http.Request) string {
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), bearerPrefix)
	return tok
}

// decodeStrict reads exactly one JSON object of known fields.
func decodeStrict(body io.Reader, v any) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("data after the JSON object")
	}
	return nil
}

// reportBodyError is a worker request body that is no JSON of the contract's shape.
type reportBodyError struct{ err error }

func (e *reportBodyError) Error() string {
	return fmt.Sprintf("the body is no JSON object of the worker contract (docs/dev/spec/worker-contract.md): %v", e.err)
}

func (e *reportBodyError) Unwrap() error { return e.err }

// writeReportError maps a worker route's error to its status; anything unknown is a 500, never a success.
func writeReportError(s *Server, w http.ResponseWriter, r *http.Request, err error) {
	var (
		tooLarge *http.MaxBytesError
		badBody  *reportBodyError
	)
	switch {
	case errors.As(err, &tooLarge):
		WriteError(w, http.StatusRequestEntityTooLarge, wire.CodeTooLarge,
			fmt.Sprintf("the body is over %d bytes; send a shorter report", tooLarge.Limit))
	case errors.As(err, &badBody), errors.Is(err, model.ErrInvalidResult), errors.Is(err, model.ErrUnknownValue),
		errors.Is(err, model.ErrInvalidUsage), errors.Is(err, report.ErrCommitRefused),
		errors.Is(err, report.ErrDescription):
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
	case errors.Is(err, report.ErrToken):
		WriteError(w, http.StatusUnauthorized, wire.CodeUnauthorized, err.Error())
	case errors.Is(err, report.ErrStaleRun), errors.Is(err, report.ErrResultStands),
		errors.Is(err, report.ErrRepeatPending):
		WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
	default:
		s.Logger().ErrorContext(r.Context(), "api: worker report", "path", r.URL.Path, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, err.Error())
	}
}
