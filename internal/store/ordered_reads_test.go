package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// keptQueries returns the query texts the store's connection holds prepared, sorted.
func keptQueries(ctx context.Context, t *testing.T, s *Store) []string {
	t.Helper()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatalf("Conn: %v", err)
	}
	var out []string
	err = conn.Raw(func(dc any) error {
		c, ok := dc.(*cacheConn)
		if !ok {
			return fmt.Errorf("driver connection is %T, want *cacheConn", dc)
		}
		for q := range c.stmts {
			out = append(out, q)
		}
		return nil
	})
	if err := errors.Join(err, conn.Close()); err != nil {
		t.Fatalf("read the kept statements: %v", err)
	}
	slices.Sort(out)
	return out
}

// queryPlan returns the EXPLAIN QUERY PLAN details of query, its parameters bound to NULL.
func queryPlan(ctx context.Context, t *testing.T, s *Store, query string) []string {
	t.Helper()
	args := make([]any, strings.Count(query, "?"))
	rows, err := s.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("explain %q: %v", query, err)
	}
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("scan plan of %q: %v", query, err)
		}
		plan = append(plan, detail)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		t.Fatalf("plan rows of %q: %v", query, err)
	}
	return plan
}

func TestOrderedReads(t *testing.T) {
	t.Run("SQ-21_the_scheduler's_per_step_reads_use_an_index_for_their_order", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newStore(t)
		reads := []func() error{
			func() error { _, err := s.ProjectTasks(ctx, project); return err },
			func() error { _, err := s.OpenTasks(ctx); return err },
			func() error { _, err := s.ArmedTimers(ctx); return err },
			func() error { _, err := s.DueTimers(ctx); return err },
			func() error { _, err := s.Holds(ctx, project); return err },
			func() error { _, err := s.AllHolds(ctx); return err },
			func() error { _, err := s.OpenQuestions(ctx); return err },
			func() error { _, err := s.Leases(ctx); return err },
			// SQ-45: the per-step event reads on the lean rows.
			func() error { _, err := s.Events(ctx, holderA); return err },
			func() error { _, err := s.TaskEventsAfter(ctx, holderA, 0, 10); return err },
			func() error { _, err := s.EventsAfter(ctx, 0, 10); return err },
			func() error { _, err := s.LastTaskEvents(ctx, holderA, 10); return err },
			func() error { _, err := s.TaskEventsOfType(ctx, holderA, model.EventTaskCreated); return err },
			func() error {
				_, err := s.LatestEventsOf(ctx, model.EventGateVerdict, []model.TaskID{holderA})
				return err
			},
			func() error { _, err := s.ProjectEventsAfter(ctx, project, model.EventMerged, 0); return err },
			func() error {
				_, err := s.LastTaskEvent(ctx, holderA, model.EventTaskCreated)
				return err
			},
			func() error {
				_, err := s.LastProjectEvent(ctx, project, model.EventTaskCreated)
				return err
			},
			func() error { _, _, err := s.LastEventAt(ctx, project); return err },
			func() error { _, err := s.LatestEvents(ctx); return err },
			func() error { _, err := s.LastEventSeq(ctx); return err },
		}
		createTasks(t, s, holderA)
		for i, read := range reads {
			if err := read(); err != nil {
				t.Fatalf("read %d: %v", i, err)
			}
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if _, err := tx.ProjectTasks(ctx, project); err != nil {
				return err
			}
			if _, err := tx.Holds(ctx, project); err != nil {
				return err
			}
			if _, err := tx.LastTaskEvent(ctx, holderA, model.EventTaskCreated); err != nil {
				return err
			}
			_, err := tx.AllHolds(ctx)
			return err
		})
		checked := 0
		for _, q := range keptQueries(ctx, t, s) {
			if !strings.Contains(q, "ORDER BY") {
				continue
			}
			checked++
			for _, step := range queryPlan(ctx, t, s, q) {
				if strings.Contains(step, "TEMP B-TREE") {
					t.Errorf("query %q sorts in a temp b-tree (%q); add an index in its ORDER BY", q, step)
				}
			}
		}
		if checked < 15 {
			t.Errorf("checked %d ordered queries, want at least 15: the reads above were not kept", checked)
		}
	})
}
