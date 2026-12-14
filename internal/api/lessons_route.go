package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// LessonsMemory reads and trims the per-project lessons memory (SCENARIOS RC-13, RC-14).
type LessonsMemory interface {
	LearnEntries(ctx context.Context, project string) ([]model.LearnEntry, error)
	LearnCounts(ctx context.Context, project string) (map[string]model.LearnCounts, error)
	DeleteLearnEntry(ctx context.Context, project string, id int64) error
}

// errNoLessons is the answer of the lessons routes when fanind runs without the memory.
var errNoLessons = errors.New("fanind runs without the lessons memory; build api.Config with Lessons")

func init() { RegisterBuiltin(registerLessons) }

func registerLessons(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/stats/lessons", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.serveLessons)
	}})
	r.Add(Route{Pattern: "DELETE /api/v1/lessons/{project}/{id}", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(s.deleteLesson)
	}})
}

// serveLessons answers the lessons memory of every project, or of ?project=, with its outcome counts.
func (s *Server) serveLessons(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Lessons == nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, errNoLessons.Error())
		return
	}
	project := r.URL.Query().Get("project")
	out, err := lessonsView(r.Context(), s.cfg.Lessons, project)
	if err != nil {
		s.Logger().ErrorContext(r.Context(), "api: lessons memory read", "project", project, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "read the lessons memory: "+err.Error())
		return
	}
	WriteJSON(w, http.StatusOK, out)
}

func lessonsView(ctx context.Context, mem LessonsMemory, project string) (wire.StatsLessons, error) {
	entries, err := mem.LearnEntries(ctx, project)
	if err != nil {
		return wire.StatsLessons{}, err
	}
	counts, err := mem.LearnCounts(ctx, project)
	if err != nil {
		return wire.StatsLessons{}, err
	}
	byProject := map[string][]model.LearnEntry{}
	for _, e := range entries {
		byProject[e.Project] = append(byProject[e.Project], e)
	}
	names := make([]string, 0, len(byProject)+len(counts))
	for p := range byProject {
		names = append(names, p)
	}
	for p := range counts {
		if _, ok := byProject[p]; !ok {
			names = append(names, p)
		}
	}
	slices.Sort(names)
	out := wire.StatsLessons{Project: project, Projects: []wire.LessonsProject{}}
	for _, p := range names {
		list := byProject[p]
		learn.Order(list)
		lp := wire.LessonsProject{Project: p, Entries: []wire.LessonEntry{}, Counts: map[string]int{}}
		for _, e := range list {
			lp.Chars += learn.Size(e)
			lp.Entries = append(lp.Entries, lessonDTO(e))
		}
		for o, n := range counts[p] {
			lp.Counts[string(o)] = n
		}
		out.Projects = append(out.Projects, lp)
	}
	return out, nil
}

func lessonDTO(e model.LearnEntry) wire.LessonEntry {
	return wire.LessonEntry{ID: e.ID, Cause: string(e.Cause), Rule: e.Rule, Why: e.Why, Bad: e.Bad, Good: e.Good,
		Trigger: e.Trigger, Check: e.Check, TaskID: string(e.TaskID), PR: e.PR, MergedAt: e.MergedAt, Hits: e.Hits,
		LastHit: e.LastHit}
}

// deleteLesson removes one entry of a project's lessons memory: 204, or 404 for an unknown one (SCENARIOS RC-13).
func (s *Server) deleteLesson(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Lessons == nil {
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, errNoLessons.Error())
		return
	}
	project := r.PathValue("project")
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, "id "+strconv.Quote(r.PathValue("id"))+
			": give the number fanin lessons lists")
		return
	}
	err = s.cfg.Lessons.DeleteLearnEntry(r.Context(), project, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		WriteError(w, http.StatusNotFound, wire.CodeNotFound, err.Error())
	case err != nil:
		s.Logger().ErrorContext(r.Context(), "api: lessons memory delete", "project", project, "err", err)
		WriteError(w, http.StatusInternalServerError, wire.CodeInternal, "delete the lesson: "+err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
