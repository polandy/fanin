package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// SettingsOwner runs the owner settings commands; an Owner without it answers 500 on the settings routes.
type SettingsOwner interface {
	AutonomySettings(ctx context.Context, projects []string) (owner.Autonomy, []owner.ProjectAutonomy, error)
	SetAutonomy(ctx context.Context, scope string, c owner.AutonomyChange) error
	ClearProjectAutonomy(ctx context.Context, project string) (bool, error)
}

const (
	shapeAutonomy = `{"policy": "autopilot|ask", "limits": {"answers_per_task": 4, "resumes_per_task": 2, ` +
		`"new_tasks_per_run": 10, "merges_per_run": 30}}`
	detailAutonomySet     = "autonomy saved"
	detailAutonomyCleared = "follows the global autonomy again"
	detailNoOwnAutonomy   = "has no autonomy of its own; it follows the global one"
)

func init() { RegisterBuiltin(registerSettings) }

// registerSettings adds the settings routes of the owner; all but the read change the store (SCENARIOS AU-23, AU-24).
func registerSettings(r *Registry) {
	handle := func(pattern string, fn func(s *Server, o SettingsOwner, r *http.Request) (any, error)) {
		r.Add(Route{Pattern: pattern, Handler: func(s *Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				o, ok := s.cfg.Owner.(SettingsOwner)
				if !ok {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
						"fanind runs without the owner settings; build api.Config with Owner")
					return
				}
				out, err := fn(s, o, r)
				if err != nil {
					writeOwnerError(s, w, r, err)
					return
				}
				WriteJSON(w, http.StatusOK, out)
			})
		}})
	}
	handle("GET /api/v1/settings", readSettings)
	handle("PUT /api/v1/settings/autonomy", func(_ *Server, o SettingsOwner, r *http.Request) (any, error) {
		return setAutonomy(o, r, store.OwnerScopeGlobal)
	})
	handle("PUT /api/v1/projects/{p}/autonomy", func(s *Server, o SettingsOwner, r *http.Request) (any, error) {
		p, err := autonomyProject(s, r)
		if err != nil {
			return nil, err
		}
		return setAutonomy(o, r, p)
	})
	handle("DELETE /api/v1/projects/{p}/autonomy", func(s *Server, o SettingsOwner, r *http.Request) (any, error) {
		p, err := autonomyProject(s, r)
		if err != nil {
			return nil, err
		}
		cleared, err := o.ClearProjectAutonomy(r.Context(), p)
		if err != nil {
			return nil, err
		}
		detail := detailAutonomyCleared
		if !cleared {
			detail = detailNoOwnAutonomy
		}
		return wire.Ack{Status: wire.StatusOK, Detail: detail}, nil
	})
}

// autonomyProject is the configured project of the path; the name of the global scope is none.
func autonomyProject(s *Server, r *http.Request) (string, error) {
	p, err := s.project(r)
	if err == nil && p == store.OwnerScopeGlobal {
		err = errUnknownProject
	}
	return p, err
}

func readSettings(s *Server, o SettingsOwner, r *http.Request) (any, error) {
	global, projects, err := o.AutonomySettings(r.Context(), s.Projects())
	if err != nil {
		return nil, err
	}
	out := wire.Settings{Global: wire.Autonomy{Policy: string(global.Policy), Limits: wireLimits(global.Limits)},
		Projects: make([]wire.ProjectAutonomy, 0, len(projects))}
	for _, p := range projects {
		out.Projects = append(out.Projects, wire.ProjectAutonomy{Project: p.Project, Own: p.Own,
			Policy: string(p.Policy), Limits: wireLimits(p.Limits)})
	}
	return out, nil
}

func wireLimits(l owner.Limits) wire.AutonomyLimits {
	return wire.AutonomyLimits{AnswersPerTask: l.AnswersPerTask, ResumesPerTask: l.ResumesPerTask,
		NewTasksPerRun: l.NewTasksPerRun, MergesPerRun: l.MergesPerRun}
}

// setAutonomy runs SetAutonomy with the wire.AutonomyRequest body; an unknown key is refused.
func setAutonomy(o SettingsOwner, r *http.Request, scope string) (any, error) {
	var req wire.AutonomyRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, &bodyError{shape: shapeAutonomy, err: err}
	}
	c := owner.AutonomyChange{Policy: (*owner.Policy)(req.Policy)}
	if l := req.Limits; l != nil {
		c.AnswersPerTask, c.ResumesPerTask = l.AnswersPerTask, l.ResumesPerTask
		c.NewTasksPerRun, c.MergesPerRun = l.NewTasksPerRun, l.MergesPerRun
	}
	if err := o.SetAutonomy(r.Context(), scope, c); err != nil {
		return nil, err
	}
	return wire.Ack{Status: wire.StatusOK, Detail: detailAutonomySet}, nil
}
