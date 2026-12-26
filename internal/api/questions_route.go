package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func init() { RegisterBuiltin(registerQuestions) }

// registerQuestions adds GET /api/v1/questions, narrowed by project and task (SCENARIOS AC-28).
func registerQuestions(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/questions", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			project, task := r.URL.Query().Get(keyProject), r.URL.Query().Get(keyTask)
			err := s.projectFilter(project)
			if msg := checkTaskIDOptional(model.TaskID(task)); err == nil && msg != "" {
				err = fmt.Errorf("parameter %s %q: %s", keyTask, task, msg)
			}
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			out, err := s.openQuestions(r.Context(), project, task)
			if err != nil {
				writeOwnerError(s, w, r, err)
				return
			}
			WriteJSON(w, http.StatusOK, out)
		})
	}})
}

// openQuestions is the open questions of project and task, empty not narrowing, with their links.
func (s *Server) openQuestions(ctx context.Context, project, task string) (wire.Questions, error) {
	out := wire.Questions{Questions: []wire.Question{}}
	qs, err := s.Source().OpenQuestions(ctx)
	if err != nil {
		return out, err
	}
	for _, q := range qs {
		if (project != "" && q.Project != project) || (task != "" && string(q.TaskID) != task) {
			continue
		}
		out.Questions = append(out.Questions, questionDTO(q))
	}
	tasks, err := s.questionTasks(ctx, out.Questions)
	if err != nil {
		return out, err
	}
	return out, s.linkQuestions(ctx, out.Questions, tasks)
}
