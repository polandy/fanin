package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// Milestones runs the milestone commands (internal/milestone; SCENARIOS MS-1 to MS-14).
type Milestones interface {
	Add(ctx context.Context, project, title, goal string) (model.Milestone, error)
	List(ctx context.Context, project string) ([]milestone.View, error)
	Show(ctx context.Context, id model.MilestoneID) (milestone.View, []model.Task, error)
	Propose(ctx context.Context, id model.MilestoneID) (model.TaskID, error)
	Close(ctx context.Context, id model.MilestoneID, reason string) error
	Move(ctx context.Context, id model.TaskID, to *model.MilestoneID, size model.Size) error
}

// The body shapes of the milestone routes.
const (
	shapeMilestone     = `{"project": "<name>", "title": "<text>", "goal": "<text>"}`
	shapeTaskMilestone = `{"milestone": "<id> or \"\" for none", "size": "S|M|L"}`
)

// The details of the milestone acks.
const (
	detailProposed  = "start question asked as task %s"
	detailMsClosed  = "milestone closed"
	detailTaskMoved = "task milestone and size set"
)

func init() { RegisterBuiltin(registerMilestones) }

func registerMilestones(r *Registry) {
	route := func(pattern string, status int, fn func(s *Server, r *http.Request) (any, error)) {
		r.Add(Route{Pattern: pattern, Handler: func(s *Server) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if s.cfg.Milestones == nil {
					WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
						"fanind runs without milestones; build api.Config with Milestones")
					return
				}
				out, err := fn(s, r)
				if err != nil {
					writeMilestoneError(s, w, r, err)
					return
				}
				WriteJSON(w, status, out)
			})
		}})
	}
	route("GET /api/v1/milestones", http.StatusOK, func(s *Server, r *http.Request) (any, error) {
		views, err := s.cfg.Milestones.List(r.Context(), r.URL.Query().Get("project"))
		out := wire.Milestones{Milestones: []wire.Milestone{}}
		for _, v := range views {
			out.Milestones = append(out.Milestones, milestoneDTO(v))
		}
		return out, err
	})
	route("POST /api/v1/milestones", http.StatusCreated, func(s *Server, r *http.Request) (any, error) {
		var req wire.MilestoneRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, &bodyError{shape: shapeMilestone, err: err}
		}
		m, err := s.cfg.Milestones.Add(r.Context(), req.Project, req.Title, req.Goal)
		return milestoneDTO(milestone.View{Milestone: m, Progress: model.MilestoneProgress{ForecastDays: -1}}), err
	})
	route("GET /api/v1/milestones/{id}", http.StatusOK, func(s *Server, r *http.Request) (any, error) {
		v, tasks, err := s.cfg.Milestones.Show(r.Context(), model.MilestoneID(r.PathValue("id")))
		if err != nil {
			return nil, err
		}
		out := wire.MilestoneDetail{Milestone: milestoneDTO(v), Tasks: []wire.Task{}}
		for _, t := range tasks {
			out.Tasks = append(out.Tasks, taskDTO(t))
		}
		return out, nil
	})
	route("POST /api/v1/milestones/{id}/propose", http.StatusOK, func(s *Server, r *http.Request) (any, error) {
		id, err := s.cfg.Milestones.Propose(r.Context(), model.MilestoneID(r.PathValue("id")))
		return wire.Ack{Status: wire.StatusOK, Detail: fmt.Sprintf(detailProposed, id)}, err
	})
	route("POST /api/v1/milestones/{id}/close", http.StatusOK, func(s *Server, r *http.Request) (any, error) {
		var req wire.ReasonRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return nil, &bodyError{shape: shapeReason, err: err}
		}
		err := s.cfg.Milestones.Close(r.Context(), model.MilestoneID(r.PathValue("id")), req.Reason)
		return wire.Ack{Status: wire.StatusOK, Detail: detailMsClosed}, err
	})
	route("POST /api/v1/tasks/{id}/milestone", http.StatusOK, func(s *Server, r *http.Request) (any, error) {
		var req wire.TaskMilestoneRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, &bodyError{shape: shapeTaskMilestone, err: err}
		}
		var to *model.MilestoneID
		if req.Milestone != nil {
			id := model.MilestoneID(*req.Milestone)
			to = &id
		}
		err := s.cfg.Milestones.Move(r.Context(), model.TaskID(r.PathValue("id")), to, model.Size(req.Size))
		return wire.Ack{Status: wire.StatusOK, Detail: detailTaskMoved}, err
	})
}

// writeMilestoneError maps a refused milestone command to 409; the rest maps as an owner command's error.
func writeMilestoneError(s *Server, w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, milestone.ErrRefused) || errors.Is(err, milestone.ErrNotEnabled) ||
		errors.Is(err, store.ErrMilestoneOpen) {
		WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
		return
	}
	writeOwnerError(s, w, r, err)
}

func milestoneDTO(v milestone.View) wire.Milestone {
	m, p := v.Milestone, v.Progress
	return wire.Milestone{ID: string(m.ID), Project: m.Project, Title: m.Title, Goal: m.Goal, State: string(m.State),
		Report: m.Report, Rounds: m.Rounds, Retro: m.Retro, Done: p.Done, Total: p.Total, Dropped: p.Dropped,
		PointsLeft: p.PointsLeft, ForecastDays: p.ForecastDays, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
		ActivatedAt: m.ActivatedAt, ClosedAt: m.ClosedAt}
}

// snapshotMilestones lists the planned and open milestones; closed ones live in GET /api/v1/milestones (MS-14).
func snapshotMilestones(ctx context.Context, s *Server) ([]wire.Milestone, error) {
	out := []wire.Milestone{}
	if s.cfg.Milestones == nil {
		return out, nil
	}
	views, err := s.cfg.Milestones.List(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("read milestones: %w", err)
	}
	for _, v := range views {
		if v.Milestone.State != model.MilestoneClosed {
			out = append(out, milestoneDTO(v))
		}
	}
	return out, nil
}
