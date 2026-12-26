package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/verifyinit"
)

func init() { RegisterBuiltin(registerTasks) }

// Intake queues task requests and edits the queued tasks that never started (internal/intake).
type Intake interface {
	Enqueue(ctx context.Context, r intake.TaskRequest) (model.Task, error)
	// Check runs Enqueue's rules and queues nothing (SCENARIOS IN-24).
	Check(ctx context.Context, r intake.TaskRequest) (intake.Checked, error)
	// Paths lists one directory of a local project's repo tree (SCENARIOS IN-25).
	Paths(ctx context.Context, project, prefix string) (intake.PathList, error)
	Edit(ctx context.Context, id model.TaskID, r intake.EditRequest) (intake.Edited, error)
}

// VerifyInit queues the verify setup task of a project (internal/verifyinit).
type VerifyInit interface {
	Init(ctx context.Context, project, app string) (model.Task, error)
}

func registerTasks(r *Registry) {
	r.Add(Route{Pattern: "POST /api/v1/projects/{p}/verify/init", StartsWork: true, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.VerifyInit == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without verify init; build api.Config with VerifyInit")
				return
			}
			p, err := s.project(r)
			if err != nil {
				WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
				return
			}
			var req wire.VerifyInitRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
					"the body is no verify init JSON, expected "+shapeVerifyInit+": "+err.Error())
				return
			}
			t, err := s.cfg.VerifyInit.Init(r.Context(), p, req.App)
			if errors.Is(err, verifyinit.ErrNoVerifyRun) || errors.Is(err, verifyinit.ErrSkillMismatch) ||
				errors.Is(err, verifyinit.ErrSkillExists) || errors.Is(err, verifyinit.ErrPaused) {
				WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
				return
			}
			if err != nil {
				writeTaskError(s, w, r, err)
				return
			}
			WriteJSON(w, http.StatusCreated, taskDTO(t))
		})
	}})
	r.Add(Route{Pattern: "POST /api/v1/tasks", Auth: AuthQueue, StartsWork: true, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Intake == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without intake; build api.Config with Intake")
				return
			}
			var req wire.TaskRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					writeTaskError(s, w, r, err)
					return
				}
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
					"the body is no task request JSON; see docs/dev/spec/api.md: "+err.Error())
				return
			}
			in, err := intakeRequest(req)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			if req.DryRun {
				writeTaskCheck(s, w, r, in)
				return
			}
			t, err := s.cfg.Intake.Enqueue(r.Context(), in)
			if err != nil {
				writeTaskError(s, w, r, err)
				return
			}
			WriteJSON(w, http.StatusCreated, taskDTO(t))
		})
	}})
	r.Add(Route{Pattern: "PATCH /api/v1/tasks/{id}", Auth: AuthQueue, Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Intake == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without intake; build api.Config with Intake")
				return
			}
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			var req wire.EditTaskRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					writeTaskError(s, w, r, err)
					return
				}
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
					"the body is no task edit JSON, expected "+shapeEditTask+": "+err.Error())
				return
			}
			edit, err := editRequest(req)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			ed, err := s.cfg.Intake.Edit(r.Context(), model.TaskID(id), edit)
			if err != nil {
				writeTaskError(s, w, r, err)
				return
			}
			dto := taskDTO(ed.Task)
			dto.Editable = true
			s.resolveAfter(r.Context(), ed.Task, &dto)
			WriteJSON(w, http.StatusOK, wire.EditedTask{Task: dto, Fields: nonNilStrings(ed.Fields),
				Warnings: nonNilStrings(ed.Warnings)})
		})
	}})
	r.Add(Route{Pattern: "GET /api/v1/tasks", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if q.Has(paramState) {
				serveTaskHistory(s, w, r)
				return
			}
			if q.Has(paramCursor) {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "cursor pages the history; add "+
					paramState+"=done, failed or canceled")
				return
			}
			status, err := openStatus(q.Get(keyStatus))
			if err == nil {
				err = s.projectFilter(q.Get(keyProject))
			}
			var limit int
			var notice string
			if err == nil && q.Has(paramLimit) {
				limit, notice, err = clampLimit(q.Get(paramLimit), 0, wire.ListPageMax)
			}
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			ts, err := s.Source().OpenTasks(r.Context())
			if err != nil {
				writeOwnerError(s, w, r, err)
				return
			}
			project := q.Get(keyProject)
			out := wire.Tasks{Tasks: []wire.Task{}, Limit: limit, Notice: notice}
			var listed []model.Task
			var ids []model.TaskID
			for _, t := range ts {
				if (project != "" && t.Project != project) || (status != "" && t.State != status) {
					continue
				}
				if limit > 0 && len(listed) == limit {
					break
				}
				listed, ids = append(listed, t), append(ids, t.ID)
			}
			facts, err := s.verdictEvents(r.Context(), ids)
			if err != nil {
				writeOwnerError(s, w, r, err)
				return
			}
			for _, t := range listed {
				dto := taskDTO(t)
				s.resolveAfter(r.Context(), t, &dto)
				s.applyVerdictEvents(r.Context(), t, &dto, facts.verdicts[t.ID], facts.triages[t.ID], facts.goes[t.ID])
				out.Tasks = append(out.Tasks, dto)
			}
			WriteJSON(w, http.StatusOK, out)
		})
	}})
}

func writeTaskError(s *Server, w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeOwnerError(s, w, r, err)
	case errors.Is(err, intake.ErrUnknownProject):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
	case errors.Is(err, intake.ErrExists):
		WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
	case errors.Is(err, intake.ErrInvalid):
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
	case errors.Is(err, intake.ErrNotEditable):
		WriteError(w, http.StatusConflict, wire.CodeConflict, err.Error())
	case errors.Is(err, intake.ErrNotYours):
		WriteError(w, http.StatusForbidden, wire.CodeForbidden, err.Error())
	default:
		writeOwnerError(s, w, r, err)
	}
}

// intakeRequest is the intake form of a task request body, with the thin-task check on (SCENARIOS IN-14).
func intakeRequest(req wire.TaskRequest) (intake.TaskRequest, error) {
	after, verified, started, err := model.SplitAfter(req.After)
	if err != nil {
		return intake.TaskRequest{}, err
	}
	return intake.TaskRequest{
		ID: model.TaskID(req.ID), Project: req.Project, Task: req.Task, Analyze: req.Analyze, Plan: req.Plan,
		Model: req.Model, Worker: req.Worker, After: after, AfterVerified: verified, AfterStarted: started, AllowedPaths: req.AllowedPaths,
		Lane:   req.Lane,
		Branch: req.Branch, PR: req.PR, Priority: model.Priority(req.Priority), Labels: req.Labels,
		Upgrade: req.Upgrade, FixFor: req.FixFor, FoundBy: model.FoundBy(req.FoundBy), Force: req.Force, Backlog: req.Backlog, Replaces: req.Replaces,
		Milestone: model.MilestoneID(req.Milestone), Size: model.Size(req.Size), Check: true,
		AcceptWarnings: req.AcceptWarnings,
	}, nil
}

// editRequest is the intake form of an edit body; an absent field stays nil.
func editRequest(req wire.EditTaskRequest) (intake.EditRequest, error) {
	out := intake.EditRequest{Task: req.Task, Title: req.Title, Model: req.Model}
	if req.Priority != nil {
		p := model.Priority(*req.Priority)
		out.Priority = &p
	}
	if req.After != nil {
		after, verified, started, err := model.SplitAfter(*req.After)
		if err != nil {
			return out, err
		}
		after = nonNilIDs(after)
		out.After, out.AfterVerified, out.AfterStarted = &after, verified, started
	}
	return out, nil
}

// nonNilStrings returns s, or an empty list for nil, so the JSON answer carries [] and never null.
func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// nonNilIDs returns ids, or an empty list for nil, so an edit that drops every wait still sets the list.
func nonNilIDs(ids []model.TaskID) []model.TaskID {
	if ids == nil {
		return []model.TaskID{}
	}
	return ids
}
