package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

const (
	paramBefore = "before"
	// actBatch is how many events one store read takes while a page is filled.
	actBatch = 100
	// actAnswerRunes is how much of an answer its sentence quotes.
	actAnswerRunes = 60
	// actDenied is the reason a confirmation closes with when the owner denies it.
	actDenied = "denied"
	// actAnswerLead starts the detail of a question_answered event.
	actAnswerLead = "owner answer for "
)

// actTypes are the event types that can be an owner act.
var actTypes = []model.EventType{
	model.EventOwnerGo, model.EventTaskCancelled, model.EventConfirmationClosed, model.EventQuestionAnswered,
	model.EventProjectPaused, model.EventProjectResumed, model.EventHoldLifted, model.EventTaskResumed,
	model.EventTaskReleased, model.EventDriven, model.EventTaskMoved, model.EventTaskPrioritized,
	model.EventTaskExpedited,
}

func init() { RegisterBuiltin(registerOwnerActs) }

// registerOwnerActs adds GET /api/v1/owner/acts, what the owner decided, newest first (SCENARIOS UT-14).
func registerOwnerActs(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/owner/acts", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit, before, err := actsParams(r)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			out, err := s.ownerActs(r.Context(), limit, before)
			if err != nil {
				writeReadError(s, w, r, "owner acts", err)
				return
			}
			WriteJSON(w, http.StatusOK, out)
		})
	}})
}

// actsParams reads limit and before; out of range is an error, not clamped.
func actsParams(r *http.Request) (limit int, before int64, err error) {
	q := r.URL.Query()
	limit = wire.OwnerActsSize
	if raw := q.Get(paramLimit); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > wire.OwnerActsMax {
			return 0, 0, fmt.Errorf("parameter %s %q is not a page size; pass %s=<n> with 1 <= n <= %d", paramLimit, raw,
				paramLimit, wire.OwnerActsMax)
		}
	}
	if raw := q.Get(paramBefore); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 0 {
			return 0, 0, fmt.Errorf("parameter %s %q is not an event number; pass %s=<seq> with seq >= 0", paramBefore,
				raw, paramBefore)
		}
	}
	return limit, before, nil
}

// ownerActs fills a page of limit acts below before; it reads one act more to know whether older ones exist.
func (s *Server) ownerActs(ctx context.Context, limit int, before int64) (wire.OwnerActs, error) {
	out := wire.OwnerActs{Acts: []wire.OwnerAct{}}
	var last int64
	for {
		evs, err := s.Source().OwnerActEvents(ctx, actTypes, before, actBatch)
		if err != nil {
			return wire.OwnerActs{}, err
		}
		for _, ev := range evs {
			before = ev.Seq
			text, err := s.actText(ctx, ev)
			if err != nil {
				return wire.OwnerActs{}, fmt.Errorf("event %d (%s): %w", ev.Seq, ev.Type, err)
			}
			if text == "" {
				continue
			}
			if len(out.Acts) == limit {
				out.NextBefore = last
				return out, nil
			}
			last = ev.Seq
			out.Acts = append(out.Acts, wire.OwnerAct{At: ev.At, Text: text, Task: string(ev.TaskID), Project: ev.Project})
		}
		if len(evs) < actBatch {
			return out, nil
		}
	}
}

// actText is the sentence of the act ev records, empty when ev is no act.
func (s *Server) actText(ctx context.Context, ev model.Event) (string, error) {
	switch ev.Type {
	case model.EventOwnerGo:
		return s.goText(ctx, ev)
	case model.EventTaskCancelled:
		return fmt.Sprintf("You cancelled %s.", ev.TaskID), nil
	case model.EventConfirmationClosed:
		return s.denialText(ctx, ev)
	case model.EventQuestionAnswered:
		return answerText(ev)
	case model.EventProjectPaused:
		return fmt.Sprintf("You paused %s.", ev.Project), nil
	case model.EventProjectResumed:
		return fmt.Sprintf("You resumed %s.", ev.Project), nil
	case model.EventHoldLifted:
		return fmt.Sprintf("You lifted the merge stop of %s.", ev.Project), nil
	case model.EventTaskResumed:
		if repairResume(ev.Detail) {
			return "", nil
		}
		return fmt.Sprintf("You resumed %s.", ev.TaskID), nil
	case model.EventTaskReleased:
		return fmt.Sprintf("You released %s.", ev.TaskID), nil
	case model.EventDriven:
		if model.DriverKind(ev.Attrs[model.AttrDriver]) != model.DriverRepair {
			return "", nil
		}
		return fmt.Sprintf("You repaired %s.", ev.TaskID), nil
	case model.EventTaskMoved, model.EventTaskPrioritized, model.EventTaskExpedited:
		if ev.Attrs[model.AttrInheritedFrom] != "" {
			return "", nil
		}
		return fmt.Sprintf("You changed the order: %s.", ev.TaskID), nil
	}
	return "", nil
}

// repairResume reports whether a task_resumed detail is the one an owner repair writes.
func repairResume(detail string) bool {
	return strings.HasPrefix(strings.TrimPrefix(detail, owner.ResumeDetail+": "), owner.RepairDetail)
}

func (s *Server) goText(ctx context.Context, ev model.Event) (string, error) {
	task, err := s.Source().TaskRef(ctx, ev.TaskID)
	if err != nil {
		return "", err
	}
	if task.PR == 0 {
		return fmt.Sprintf("You approved the merge of %s.", ev.TaskID), nil
	}
	return fmt.Sprintf("You approved the merge of %s #%d.", ev.Project, task.PR), nil
}

// denialText reads a detail "<cf id> <status>: <why>"; only the owner's denial is an act.
func (s *Server) denialText(ctx context.Context, ev model.Event) (string, error) {
	id, rest, _ := strings.Cut(ev.Detail, " ")
	status, why, ok := strings.Cut(rest, ": ")
	if !ok {
		return "", fmt.Errorf("detail %q is not \"<confirmation> <status>: <why>\"", ev.Detail)
	}
	if model.ConfirmStatus(status) != model.ConfirmDenied || why != actDenied {
		return "", nil
	}
	c, err := s.Source().ConfirmationByID(ctx, id)
	if err != nil {
		return "", err
	}
	verb := "merge"
	if c.Action == model.ConfirmCancel {
		verb = "cancel"
	}
	return fmt.Sprintf("You denied the %s of %s.", verb, ev.TaskID), nil
}

// answerText quotes the start of an answer the owner gave.
func answerText(ev model.Event) (string, error) {
	if model.Answerer(ev.Attrs[model.AttrAnsweredBy]) != model.AnswererOwner {
		return "", nil
	}
	rest, lead := strings.CutPrefix(ev.Detail, actAnswerLead)
	_, answer, ok := strings.Cut(rest, ": ")
	if !lead || !ok {
		return "", fmt.Errorf("detail %q is not %q<run or task>: <answer>", ev.Detail, actAnswerLead)
	}
	if runes := []rune(answer); len(runes) > actAnswerRunes {
		answer = string(runes[:actAnswerRunes])
	}
	return fmt.Sprintf("You answered \"%s\" for %s.", answer, ev.TaskID), nil
}
