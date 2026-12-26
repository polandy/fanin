package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

const (
	// HandoverAnswerMax is how many runes of a question, an answer or a note an answers line keeps.
	HandoverAnswerMax = 400
	// answerLine and answerNote render an answered question and the note that came with its answer.
	answerLine = "%s → %s"
	answerNote = " (note: %s)"
)

// handoverAnswers lists the answers to the worker questions of the task's runs, oldest first, with the note that
// came with each (SCENARIOS AW-70); an unreadable store fails the handover.
func (s *Scheduler) handoverAnswers(ctx context.Context, id model.TaskID) ([]string, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: read the questions of %s: %w", id, err)
	}
	notes, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventOwnerNote)
	if err != nil {
		return nil, fmt.Errorf("sched: read the owner notes of %s: %w", id, err)
	}
	var out []string
	for _, q := range qs {
		if !workerQuestion(q.Kind) || q.AnsweredAt.IsZero() || q.AnsweredBy == model.AnsweredByFanin {
			continue
		}
		line := fmt.Sprintf(answerLine, cut(q.Question), cut(q.Answer))
		for _, n := range notes {
			if n.At.Equal(q.AnsweredAt) {
				line += fmt.Sprintf(answerNote, cut(n.Detail))
			}
		}
		out = append(out, line)
	}
	return out, nil
}

// workerQuestion reports whether kind is a question a worker asked, not one of fanind's own.
func workerQuestion(kind model.QuestionKind) bool {
	return slices.Contains([]model.QuestionKind{model.QuestionTranscript, model.QuestionDialog, model.QuestionTool,
		model.QuestionScope}, kind)
}

// cut puts text on one line and keeps at most HandoverAnswerMax runes of it.
func cut(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > HandoverAnswerMax {
		return string(r[:HandoverAnswerMax]) + "…"
	}
	return text
}
