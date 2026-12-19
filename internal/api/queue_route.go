package api

import (
	"net/http"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func init() { RegisterBuiltin(registerQueue) }

// registerQueue adds GET /api/v1/queue: per project the queued tasks in the scheduler's pick order with the reason
// each waits (SCENARIOS CH-47).
func registerQueue(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/queue", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.cfg.Queue == nil {
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"fanind runs without a scheduler; build api.Config with Queue")
				return
			}
			WriteJSON(w, http.StatusOK, queueView(s.cfg.Queue(), s.Projects()))
		})
	}})
}

// queueView lists a queue for each project of names in that order; one the scheduler has not published yet is empty.
func queueView(published []model.ProjectQueue, names []string) wire.QueueView {
	out := wire.QueueView{Projects: make([]wire.ProjectQueue, 0, len(names))}
	for _, name := range names {
		q := wire.ProjectQueue{Project: name, Entries: []wire.QueueEntry{}}
		if i := slices.IndexFunc(published, func(p model.ProjectQueue) bool { return p.Project == name }); i >= 0 {
			q = queueDTO(published[i])
		}
		out.Projects = append(out.Projects, q)
	}
	return out
}

func queueDTO(q model.ProjectQueue) wire.ProjectQueue {
	out := wire.ProjectQueue{Project: q.Project, Paused: q.Paused, Slots: q.Slots, MaxParallel: q.MaxParallel,
		Entries: make([]wire.QueueEntry, 0, len(q.Entries))}
	for _, e := range q.Entries {
		we := wire.QueueEntry{ID: string(e.Task.ID), Title: e.Task.Title, Priority: string(e.Task.Priority), Rank: e.Task.Rank,
			FixLane: e.Task.FixLane, Lane: e.Task.Lane, Position: e.Position, Overlap: e.Overlap}
		for _, a := range e.Task.After {
			we.After = append(we.After, string(a))
		}
		if w := e.Wait; w != nil {
			we.Wait = &wire.QueueWait{Kind: string(w.Kind), Class: string(w.Class), BlockedBy: string(w.Root), Short: w.Short, Text: w.Text}
		}
		out.Entries = append(out.Entries, we)
	}
	return out
}
