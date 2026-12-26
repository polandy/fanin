package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// CausesReader reads the recurring costs of one window (store.Store).
type CausesReader interface {
	StatsCauses(ctx context.Context, project string, from, to time.Time) (model.CauseStats, error)
}

func init() { RegisterBuiltin(registerCauses) }

// registerCauses serves GET /api/v1/stats/causes (SCENARIOS SF-91).
func registerCauses(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/stats/causes", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rng, project, err := causesParams(s, r)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			out, err := readCauses(r.Context(), s, rng, project)
			if err != nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "read the recurring costs: "+err.Error())
				return
			}
			WriteJSON(w, http.StatusOK, out)
		})
	}})
}

func causesParams(s *Server, r *http.Request) (model.Range, string, error) {
	rng, err := model.ParseRange(r.URL.Query().Get("range"))
	if err != nil {
		return "", "", err
	}
	project := r.URL.Query().Get("project")
	if project != "" && s.cfg.Projects != nil {
		if known := s.cfg.Projects(); !slices.Contains(known, project) {
			return "", "", fmt.Errorf("%w %q; use one of %s or leave project out for all", errUnknownProject, project,
				strings.Join(known, ", "))
		}
	}
	return rng, project, nil
}

func readCauses(ctx context.Context, s *Server, rng model.Range, project string) (wire.StatsCauses, error) {
	if s.cfg.Causes == nil {
		return wire.StatsCauses{}, errors.New("fanind runs without the causes reader; build api.Config with Causes")
	}
	window := rng.Window(s.Clock().Now())
	cur, err := s.cfg.Causes.StatsCauses(ctx, project, window.From, window.To)
	if err != nil {
		return wire.StatsCauses{}, err
	}
	before := window.Previous()
	prev, err := s.cfg.Causes.StatsCauses(ctx, project, before.From, before.To)
	if err != nil {
		return wire.StatsCauses{}, err
	}
	targets := model.DefaultTargets()
	if s.cfg.StatsTargets != nil {
		targets = s.cfg.StatsTargets()
	}
	out := wire.StatsCauses{Range: string(rng), Project: project, From: window.From, To: window.To, Gated: cur.Gated,
		PreviousGated: prev.Gated, Rows: []wire.StatsCauseRow{}}
	if !cur.AnswersFrom.IsZero() {
		out.AnswersFrom = &cur.AnswersFrom
	}
	for _, c := range model.CauseRows(cur, prev, window, targets) {
		out.Rows = append(out.Rows, wire.StatsCauseRow{Key: c.Key, Tasks: c.Tasks, Rate: c.Rate,
			PreviousTasks: c.PrevTasks, PreviousRate: c.PrevRate, Status: string(c.Status)})
	}
	return out, nil
}
