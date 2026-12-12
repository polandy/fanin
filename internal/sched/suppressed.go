package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/eventrate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// suppressedAlarm raises the event-rate alarm of the type an event_suppressed dropped (SCENARIOS SQ-23).
func (s *Scheduler) suppressedAlarm(ctx context.Context, p config.Project, ev model.Event) {
	typ := model.EventType(ev.Attrs[model.AttrSuppressedType])
	log := s.logFor(p.Name, ev.TaskID, ev.RunID)
	note := notify.Note{Project: p.Name, TaskID: ev.TaskID, Text: "event rate exceeded: " + ev.Detail,
		Priority: notify.PriorityHigh, Key: eventrate.NoteKey(typ), State: eventrate.NoteState}
	s.goCounted(ctx, log, func(ctx context.Context) { s.note(ctx, log, model.Run{ID: ev.RunID, TaskID: ev.TaskID}, note) })
}
