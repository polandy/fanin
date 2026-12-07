package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// minSubjectWord is the shortest word of a task's subject that a nothing reason must name one of (OC-46).
const minSubjectWord = 4

// genericWords are subject words too common to show that a reason is about the task.
var genericWords = []string{"follow", "task", "item", "done", "with", "from", "that", "this", "when", "into", "have",
	"does", "must", "only"}

// subjectOf is what a nothing reason of run should be about: an owner task's title, else the picked hint.
func subjectOf(task model.Task, run model.Run) string {
	if task.OwnerTask {
		return strings.TrimPrefix(task.Title, store.FollowUpTitle)
	}
	return run.Hint
}

// subjectWords are the distinctive lower-case words of subject.
func subjectWords(subject string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(subject), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= minSubjectWord && !slices.Contains(genericWords, w) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// offTopic reports whether reason names none of the words of subject; a subject without such words is never off topic.
func offTopic(subject, reason string) bool {
	words := subjectWords(subject)
	reason = strings.ToLower(reason)
	return len(words) > 0 && !slices.ContainsFunc(words, func(w string) bool { return strings.Contains(reason, w) })
}

// flagOffTopicNothing logs a warning and a nothing_off_topic event when a nothing reason is about another subject
// than the task's (SCENARIOS OC-46); the result is accepted either way.
func (s *Scheduler) flagOffTopicNothing(ctx context.Context, p config.Project, task model.Task, run model.Run,
	reason string) error {
	subject := subjectOf(task, run)
	if !offTopic(subject, reason) {
		return nil
	}
	detail := fmt.Sprintf("nothing reason names none of the task's subject %q: %s", subject, reason)
	s.logFor(p.Name, task.ID, run.ID).WarnContext(ctx, "sched: "+detail)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventNothingOffTopic, Project: p.Name, TaskID: task.ID,
			RunID: run.ID, Detail: detail})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the off-topic nothing of task %s: %w", task.ID, err)
	}
	return nil
}
