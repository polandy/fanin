package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// autonomyBetween reads the autopilot rows at lo < at <= hi: the automatic answers and refusals, then the owner waits,
// paired over every question event of the tasks answered in the window (SCENARIOS AU-40).
func (s *Store) autonomyBetween(ctx context.Context, lo, hi int64) ([]model.AutonomyRow, error) {
	auto, err := s.autonomyEvents(ctx, `e.type_id IN (SELECT id FROM event_types WHERE name IN (?, ?))
		AND e.at > ? AND e.at <= ?`, string(model.EventAutoAnswered), string(model.EventAutoRefused), lo, hi)
	if err != nil {
		return nil, err
	}
	questions, err := s.autonomyEvents(ctx, `e.type_id IN (SELECT id FROM event_types WHERE name IN (?, ?))
		AND e.at <= ? AND e.task_id IN (SELECT a.task_id FROM events a
			WHERE a.type_id IN (SELECT id FROM event_types WHERE name = ?) AND a.at > ? AND a.at <= ?)`,
		string(model.EventQuestionAsked), string(model.EventQuestionAnswered), hi,
		string(model.EventQuestionAnswered), lo, hi)
	if err != nil {
		return nil, err
	}
	rows := model.AutonomyRows(append(auto, questions...))
	return slices.DeleteFunc(rows, func(r model.AutonomyRow) bool { return toDB(r.At) <= lo }), nil
}

// autonomyEvents reads the events where matches, with only the attrs the autopilot measures use; attrs that are not
// JSON count as none, as for every other stats read.
func (s *Store) autonomyEvents(ctx context.Context, where string, args ...any) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.task_id, `+projectName+`, `+typeName+`, e.detail, e.at,
		`+attrColumn(model.AttrKind)+`, `+attrColumn(model.AttrClass)+`, `+attrColumn(model.AttrLimit)+`,
		`+attrColumn(model.AttrAnsweredBy)+`, `+attrColumn(model.AttrRule)+`,
		`+attrColumn(model.AttrQuestion)+` FROM events e WHERE `+where+` ORDER BY e.seq`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the autopilot events: %w", err)
	}
	evs, err := scanAll(rows, scanAutonomyEvent)
	if err != nil {
		return nil, fmt.Errorf("store: read the autopilot events: %w", err)
	}
	return evs, nil
}

// attrColumn selects the attr key of event e; empty when it has none.
func attrColumn(key string) string {
	return `COALESCE(CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.` + key + `') END, '')`
}

func scanAutonomyEvent(sc scanner) (model.Event, error) {
	var (
		ev                              model.Event
		id, typ, kind, class, limit, by string
		rule, question                  string
		at                              int64
	)
	if err := sc.Scan(&id, &ev.Project, &typ, &ev.Detail, &at, &kind, &class, &limit, &by, &rule, &question); err != nil {
		return model.Event{}, err
	}
	ev.TaskID, ev.Type, ev.At = model.TaskID(id), model.EventType(typ), fromDB(at)
	ev.Attrs = model.Attrs{model.AttrKind: kind, model.AttrClass: class, model.AttrLimit: limit, model.AttrAnsweredBy: by,
		model.AttrRule: rule, model.AttrQuestion: question}
	return ev, nil
}
