package api

import (
	"context"
	"net/http"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/stats"
)

// AfterWindowReader reads the after-edges and the events the overlap windows are computed from.
type AfterWindowReader interface {
	AfterWindowData(ctx context.Context, project string, since time.Time) (stats.AfterWindowInput, error)
}

func init() { RegisterBuiltin(registerAfterWindows) }

// registerAfterWindows serves GET /api/v1/stats/after-windows (SCENARIOS SF-42).
func registerAfterWindows(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/stats/after-windows", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.AfterWindows == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the after-window reader; build api.Config with AfterWindows")
				return
			}
			span, err := stats.ParseSince(r.URL.Query().Get("since"))
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "since: "+err.Error())
				return
			}
			now, project := s.Clock().Now(), r.URL.Query().Get("project")
			in, err := s.cfg.AfterWindows.AfterWindowData(r.Context(), project, now.Add(-span))
			if err != nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "read the after-edge windows: "+err.Error())
				return
			}
			in.ActiveLimit = s.activeLimits()
			rows, sums := stats.AfterWindows(in)
			WriteJSON(w, http.StatusOK, afterWindowsDTO(rows, sums, now.Add(-span), now, project))
		})
	}})
}

// activeLimits answers each configured project's max_active_prs; a project whose config is unreadable has none, which
// reads as the default.
func (s *Server) activeLimits() map[string]int {
	limits := map[string]int{}
	if s.cfg.ProjectInfo == nil || s.cfg.Projects == nil {
		return limits
	}
	for _, p := range s.cfg.Projects() {
		if info, err := s.cfg.ProjectInfo(p); err == nil {
			limits[p] = info.MaxActivePRs
		}
	}
	return limits
}

func afterWindowsDTO(rows []stats.AfterEdgeRow, sums []stats.AfterWindowSum, since, now time.Time, project string) wire.StatsAfterWindows {
	out := wire.StatsAfterWindows{Since: since, To: now, Project: project, Edges: []wire.StatsAfterWindowEdge{},
		Projects: []wire.StatsAfterWindowProject{}}
	for _, r := range rows {
		e := wire.StatsAfterWindowEdge{Project: r.Project, Child: string(r.Child), Parent: string(r.Parent),
			Status: string(r.Status), WindowSeconds: r.WindowSeconds, CoveredSeconds: r.CoveredSeconds,
			HeadChanged: r.HeadChanged, OtherReady: r.OtherReady, LaneFree: r.LaneFree}
		if !r.GreenAt.IsZero() {
			e.GreenAt = &r.GreenAt
		}
		if !r.MergedAt.IsZero() {
			e.MergedAt = &r.MergedAt
		}
		out.Edges = append(out.Edges, e)
	}
	for _, s := range sums {
		out.Projects = append(out.Projects, wire.StatsAfterWindowProject(s))
	}
	return out
}
