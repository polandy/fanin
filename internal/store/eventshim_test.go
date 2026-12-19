package store

import (
	"context"
	"io/fs"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// leanEventsMigration is the migration that moves events onto lean rows (SCENARIOS SQ-45).
const leanEventsMigration = "0103_lean_events.sql"

// leanEventsOn gives a store opened before leanEventsMigration the lean event tables, so the current Tx code can
// append to it; leanEventsOff folds what it appended back into the old table.
func leanEventsOn(t *testing.T, s *Store) {
	t.Helper()
	body, err := fs.ReadFile(migrationFS, migrationDir+"/"+leanEventsMigration)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(context.Background(), string(body)); err != nil {
		t.Fatalf("lean event tables on the old schema: %v", err)
	}
}

func leanEventsOff(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `
		INSERT INTO events_old (seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs)
			SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state, actor, attrs FROM events_v;
		DROP VIEW events_v;
		DROP TABLE events;
		DROP TABLE event_types;
		DROP TABLE projects;
		DROP TABLE event_run_ids;
		DROP TABLE project_latest;
		DROP TABLE event_rebuild;
		DELETE FROM sqlite_sequence WHERE name = 'events';
		ALTER TABLE events_old RENAME TO events;
		CREATE INDEX events_task ON events (task_id, seq);
		CREATE INDEX events_project ON events (project, seq);
		CREATE INDEX events_type ON events (type, seq);
		CREATE UNIQUE INDEX events_late_result_once ON events (run_id, detail) WHERE type = 'late_result';`); err != nil {
		t.Fatalf("fold the lean events back into the old schema: %v", err)
	}
}

// rawEvent inserts an event row the model may refuse, such as one with broken attrs, through the dictionaries.
func rawEvent(t *testing.T, s *Store, typ model.EventType, proj, task string, at int64, from, to, attrs string) {
	t.Helper()
	if _, err := s.db.ExecContext(context.Background(), `
		INSERT OR IGNORE INTO event_types (name) VALUES (?1);
		INSERT OR IGNORE INTO projects (name) VALUES (?2);
		INSERT INTO events (type_id, project_id, task_id, run_no, at, detail, from_state, to_state, actor, attrs)
			VALUES ((SELECT id FROM event_types WHERE name = ?1), (SELECT id FROM projects WHERE name = ?2), ?3, 0, ?4,
			'', ?5, ?6, '', ?7);
		INSERT INTO project_latest (project_id, seq) VALUES ((SELECT id FROM projects WHERE name = ?2),
			last_insert_rowid()) ON CONFLICT (project_id) DO UPDATE SET seq = excluded.seq;`,
		string(typ), proj, task, at, from, to, attrs); err != nil {
		t.Fatalf("insert a raw %s event: %v", typ, err)
	}
}
