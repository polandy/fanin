package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verify/formal"
)

// ErrFormalUnknownProject is the coverage provider's answer for a project that is not configured.
var ErrFormalUnknownProject = errors.New("api: unknown project for formal results")

// FormalStore reads the stored formal results (SCENARIOS FV-13).
type FormalStore interface {
	FormalResultsByRun(ctx context.Context, run model.RunID) ([]model.FormalResult, error)
	FormalResultsByProject(ctx context.Context, project string) ([]model.FormalResult, error)
}

// FormalCoverage reads a project's properties from its coverage files; an unknown project is ErrFormalUnknownProject.
type FormalCoverage interface {
	Properties(ctx context.Context, project string) ([]formal.Record, error)
}

func init() { RegisterBuiltin(registerFormal) }

func registerFormal(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/projects/{p}/formal", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.serveFormalProject)
	}})
	r.Add(Route{Pattern: "GET /api/v1/runs/{id}/formal", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.serveFormalRun)
	}})
}

func (s *Server) formalFail(w http.ResponseWriter, r *http.Request, what string, err error) {
	s.Logger().ErrorContext(r.Context(), "api: formal results", "path", r.URL.Path, "err", err)
	WriteError(w, http.StatusInternalServerError, wire.CodeInternal, what+": "+err.Error())
}

func (s *Server) serveFormalProject(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Formal == nil || s.cfg.FormalCoverage == nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
			"fanind runs without formal results; build api.Config with Formal and FormalCoverage")
		return
	}
	project := r.PathValue("p")
	recs, err := s.cfg.FormalCoverage.Properties(r.Context(), project)
	if errors.Is(err, ErrFormalUnknownProject) {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
		return
	}
	if err != nil {
		s.formalFail(w, r, "read the formal coverage of "+project, err)
		return
	}
	stored, err := s.cfg.Formal.FormalResultsByProject(r.Context(), project)
	if err != nil {
		s.formalFail(w, r, "read the formal results of "+project, err)
		return
	}
	latest := map[string]model.FormalResult{}
	for _, f := range stored {
		latest[f.Area] = f
	}
	out := wire.FormalProject{Project: project, Properties: []wire.FormalProperty{}}
	for _, rec := range recs {
		p := wire.FormalProperty{Area: rec.Area, Property: rec.Property, Statement: rec.Statement, Harm: rec.Harm,
			Tool: rec.Tool, Bounds: rec.Bounds, SyncCommit: rec.SyncCommit, Coverage: append([]string{}, rec.Files...)}
		if f, ok := latest[rec.Area]; ok {
			at := f.CheckedAt
			p.Outcome, p.Stale, p.CheckedAt, p.RunID = f.Outcome, f.Outcome == formalOutcomeStale, &at, string(f.RunID)
		}
		out.Properties = append(out.Properties, p)
	}
	WriteJSON(w, http.StatusOK, out)
}

// formalOutcomeStale is the outcome that marks a property's model as out of date.
const formalOutcomeStale = "stale"

func (s *Server) serveFormalRun(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Formal == nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
			"fanind runs without formal results; build api.Config with Formal")
		return
	}
	id := r.PathValue("id")
	stored, err := s.cfg.Formal.FormalResultsByRun(r.Context(), model.RunID(id))
	if err != nil {
		s.formalFail(w, r, "read the formal results of run "+id, err)
		return
	}
	if len(stored) == 0 {
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, "run "+id+" has no formal results")
		return
	}
	out := wire.FormalRun{RunID: id, Results: []wire.FormalResult{}}
	for _, f := range stored {
		steps := []string{}
		if len(f.Counterexample) > 0 {
			if err := json.Unmarshal(f.Counterexample, &steps); err != nil {
				s.formalFail(w, r, "read the counterexample of run "+id, fmt.Errorf("stored counterexample of area %s is not a list of steps: %w", f.Area, err))
				return
			}
		}
		res := wire.FormalResult{Area: f.Area, Outcome: f.Outcome, Tool: f.Tool, ToolVersion: f.ToolVersion,
			Bounds: f.Bounds, Counterexample: steps, SyncCommit: f.SyncCommit, HeadSHA: f.HeadSHA, CheckedAt: f.CheckedAt}
		if len(f.StateGraph) > 0 {
			res.StateGraph = &wire.FormalGraph{}
			if err := json.Unmarshal(f.StateGraph, res.StateGraph); err != nil {
				s.formalFail(w, r, "read the state graph of run "+id, fmt.Errorf("stored state graph of area %s is not {nodes, edges}: %w", f.Area, err))
				return
			}
		}
		out.Results = append(out.Results, res)
	}
	WriteJSON(w, http.StatusOK, out)
}
