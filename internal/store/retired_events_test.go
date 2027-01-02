package store

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestRetiredLoadEvents: see SCENARIOS SQ-57. A store of an older fanind still reads the event rows of the retired
// load keeper: a host_load of a task and a host_idle daemon event keep their attrs and read back.
func TestRetiredLoadEvents(t *testing.T) {
	cases := []struct {
		name     string
		typ      model.EventType
		project  string
		task     model.TaskID
		ordinary model.EventType
		oldAttrs string
	}{
		{"SQ-57_host_load_with_a_task_reads_with_its_attrs", model.EventHostLoad, project, "t1",
			model.EventMerged, `{"host":"host-a","load_was":"ok","load_state":"full","measure":"load","value":"3.1","limit":"2"}`},
		{"SQ-57_host_idle_as_a_daemon_event_reads_with_its_attrs", model.EventHostIdle, "", "",
			model.EventConfigReloaded,
			`{"host":"host-a","host_idle_state":"idle","free":"0","waiting":"2","kind":"ready","task":"t-1","since":"2026-12-01T10:00:00Z"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			ctx := context.Background()
			if tc.task != "" {
				createTasks(t, s, string(tc.task))
			}
			var oldSeq int64
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				var err error
				oldSeq, err = tx.AppendEvent(ctx, model.Event{Type: tc.ordinary, Project: tc.project,
					TaskID: tc.task, Detail: "the row an older fanind wrote"})
				return err
			})
			// The old row is not appended but made by raw SQL: its type id and attrs take the shape the
			// retired load keeper wrote, which the append API could never store today.
			if _, err := s.db.ExecContext(ctx, `INSERT INTO event_types (name) VALUES (?) ON CONFLICT (name) DO NOTHING`,
				string(tc.typ)); err != nil {
				t.Fatalf("name %s in the event_types dictionary: %v", tc.typ, err)
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE events SET type_id = (SELECT id FROM event_types WHERE name = ?), attrs = ? WHERE seq = ?`,
				string(tc.typ), tc.oldAttrs, oldSeq); err != nil {
				t.Fatalf("make the old %s row: %v", tc.typ, err)
			}
			want := model.Attrs{}
			if err := json.Unmarshal([]byte(tc.oldAttrs), &want); err != nil {
				t.Fatalf("read the wanted attrs: %v", err)
			}
			// LatestEvents while the old row is the newest of its project.
			latest, err := s.LatestEvents(ctx)
			if err != nil || len(latest) != 1 {
				t.Fatalf("LatestEvents while the old row is the newest = %v, %v; want one event, the old row", latest, err)
			}
			if latest[0].Type != tc.typ {
				t.Errorf("LatestEvents type = %q, want %q", latest[0].Type, tc.typ)
			}
			if diff := cmp.Diff(want, latest[0].Attrs); diff != "" {
				t.Errorf("LatestEvents attrs of the %s row (-want +got):\n%s", tc.typ, diff)
			}
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: tc.ordinary, Project: tc.project,
					TaskID: tc.task, Detail: "the ordinary event after the old row"})
				return err
			})
			evs, err := s.EventsAfter(ctx, oldSeq-1, 10)
			if err != nil || len(evs) != 2 {
				t.Fatalf("EventsAfter = %d events, %v; want the old row and the ordinary event after it", len(evs), err)
			}
			if evs[0].Type != tc.typ || evs[0].Project != tc.project || evs[0].TaskID != tc.task {
				t.Errorf("EventsAfter read %q of project %q task %q, want the %s row of project %q task %q",
					evs[0].Type, evs[0].Project, evs[0].TaskID, tc.typ, tc.project, tc.task)
			}
			if diff := cmp.Diff(want, evs[0].Attrs); diff != "" {
				t.Errorf("EventsAfter attrs of the %s row (-want +got):\n%s", tc.typ, diff)
			}
			if evs[1].Type != tc.ordinary || evs[1].Detail != "the ordinary event after the old row" {
				t.Errorf("EventsAfter read %q %q after the old row, want the ordinary event", evs[1].Type, evs[1].Detail)
			}
			if tc.task == "" {
				return
			}
			evs, err = s.Events(ctx, tc.task)
			if err != nil || len(evs) != 3 {
				t.Fatalf("Events(%s) = %d events, %v; want task_created, the old row and the ordinary event after it", tc.task, len(evs), err)
			}
			if evs[0].Type != model.EventTaskCreated || evs[1].Type != tc.typ {
				t.Errorf("Events(%s) read %q then %q, want task_created then the %s row", tc.task, evs[0].Type, evs[1].Type, tc.typ)
			}
			if diff := cmp.Diff(want, evs[1].Attrs); diff != "" {
				t.Errorf("Events(%s) attrs of the %s row (-want +got):\n%s", tc.task, tc.typ, diff)
			}
		})
	}
}
