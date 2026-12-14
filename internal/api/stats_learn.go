package api

import (
	"context"
	"net/http"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// LearnReader reads the learn tasks with their counts before and after the merge (store.Store).
type LearnReader interface {
	LearnRows(ctx context.Context, project string, now time.Time) ([]model.LearnRow, error)
}

func init() { RegisterBuiltin(registerLearn) }

// registerLearn serves GET /api/v1/stats/learn (SCENARIOS LR-9).
func registerLearn(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/stats/learn", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Learn == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without the learn reader; build api.Config with Learn")
				return
			}
			project := r.URL.Query().Get("project")
			rows, err := s.cfg.Learn.LearnRows(r.Context(), project, s.Clock().Now())
			if err != nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "read the learn tasks: "+err.Error())
				return
			}
			WriteJSON(w, http.StatusOK, learnDTO(rows, project))
		})
	}})
}

func learnDTO(rows []model.LearnRow, project string) wire.StatsLearn {
	out := wire.StatsLearn{Project: project, Tasks: []wire.StatsLearnTask{}}
	for _, l := range rows {
		t := wire.StatsLearnTask{Task: string(l.TaskID), Project: l.Project, Cause: string(l.Cause),
			State: string(l.State), PR: l.PR, Before: l.Count, Threshold: l.Threshold,
			WindowSeconds: int64(l.Window / time.Second), After: l.After, Dropped: l.Dropped, CreatedAt: l.CreatedAt,
			MergeCommit: l.MergeCommit, Kind: string(l.Kind), Parent: string(l.Parent), Verdict: string(l.Verdict)}
		if l.Merged() {
			t.MergedAt = &l.MergedAt
		}
		out.Tasks = append(out.Tasks, t)
	}
	return out
}
