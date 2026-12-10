package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

func init() { RegisterBuiltin(registerWait) }

func registerWait(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/wait", Handler: func(s *Server) http.Handler {
		return s.stream(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { wait(s, w, r) }))
	}})
}

// wait answers the first event after the cursor (default: the newest event now), only an owner-attention one with
// owner=true. It blocks until one is logged; a cancelled request ends without an answer (see SCENARIOS WA-2).
func wait(s *Server, w http.ResponseWriter, r *http.Request) {
	ctx, src := r.Context(), s.Source()
	q := r.URL.Query()
	ownerOnly := false
	if raw := q.Get("owner"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			WriteError(w, http.StatusBadRequest, wire.CodeBadRequest,
				fmt.Sprintf("owner=%q is no boolean; pass owner=true or leave it out", raw))
			return
		}
		ownerOnly = v
	}
	changed := src.Changed()
	last, err := cursor(r)
	if err != nil {
		WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
		return
	}
	if q.Get("after") == "" && r.Header.Get("Last-Event-ID") == "" {
		if last, err = src.LastEventSeq(ctx); err != nil {
			writeOwnerError(s, w, r, fmt.Errorf("read the last event: %w", err))
			return
		}
	}
	for {
		events, err := src.EventsAfter(ctx, last, eventBatch)
		if err != nil {
			if ctx.Err() == nil {
				writeOwnerError(s, w, r, fmt.Errorf("read events after %d: %w", last, err))
			}
			return
		}
		for _, ev := range events {
			live := true
			if ownerOnly && owner.NeedsAttention(ev) {
				if live, err = stillActionable(ctx, src, ev); err != nil {
					if ctx.Err() == nil {
						writeOwnerError(s, w, r, fmt.Errorf("read the question of event %d: %w", ev.Seq, err))
					}
					return
				}
			}
			if live && (!ownerOnly || owner.NeedsAttention(ev)) {
				WriteJSON(w, http.StatusOK, eventDTO(ev))
				return
			}
			last = ev.Seq
		}
		if len(events) == eventBatch {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
			changed = src.Changed()
		}
	}
}

// stillActionable reports false for a question_asked whose question was closed since; any other event, and a
// question_asked without a question ID, stays actionable. An unreadable question is an error, not a verdict.
func stillActionable(ctx context.Context, src Source, ev model.Event) (bool, error) {
	if ev.Type != model.EventQuestionAsked || ev.Attrs[model.AttrQuestion] == "" {
		return true, nil
	}
	q, err := src.Question(ctx, ev.Attrs[model.AttrQuestion])
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return q.AnsweredAt.IsZero(), nil
}
