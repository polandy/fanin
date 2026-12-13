package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

const lessonSelect = `SELECT project, rule, text, layer, source, first_at, last_hit_at, hits, archived_at, proposal
	FROM lessons WHERE project = ? AND (archived_at != 0) = ? ORDER BY project, rule`

// Lessons reads the hot lessons of project, or with archived its cold archive, by rule (SCENARIOS QL-25, QL-26).
func (s *Store) Lessons(ctx context.Context, project string, archived bool) ([]model.Lesson, error) {
	rows, err := s.db.QueryContext(ctx, lessonSelect, project, archived)
	return scanLessons(rows, err, project)
}

// Lessons reads the hot lessons of project, or with archived its cold archive, inside the transaction.
func (t *Tx) Lessons(ctx context.Context, project string, archived bool) ([]model.Lesson, error) {
	rows, err := t.tx.QueryContext(ctx, lessonSelect, project, archived)
	return scanLessons(rows, err, project)
}

func scanLessons(rows *sql.Rows, err error, project string) (_ []model.Lesson, rerr error) {
	if err != nil {
		return nil, fmt.Errorf("store: read the lessons of %s: %w", project, err)
	}
	defer func() {
		if err := rows.Close(); err != nil && rerr == nil {
			rerr = fmt.Errorf("store: close the lessons of %s: %w", project, err)
		}
	}()
	var out []model.Lesson
	for rows.Next() {
		var (
			l                     model.Lesson
			layer, proposal       string
			first, last, archived int64
		)
		if err := rows.Scan(&l.Project, &l.Rule, &l.Text, &layer, &l.Source, &first, &last, &l.Hits, &archived,
			&proposal); err != nil {
			return nil, fmt.Errorf("store: scan a lesson of %s: %w", project, err)
		}
		l.Layer, l.Proposal = model.Layer(layer), model.TaskID(proposal)
		l.First, l.LastHit, l.Archived = fromDB(first), fromDB(last), fromDB(archived)
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the lessons of %s: %w", project, err)
	}
	return out, nil
}

// HitLesson records one sighting of h's rule now: a new rule starts with one hit, a known one counts one more, takes
// h's layer and non-empty text, and leaves the archive (SCENARIOS QL-25, QL-26).
func (t *Tx) HitLesson(ctx context.Context, h model.LessonHit) error {
	text := h.Text
	if text == "" {
		text = h.Rule
	}
	now := toDB(t.now)
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO lessons (project, rule, text, layer, source, first_at, last_hit_at,
		hits) VALUES (?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT (project, rule) DO UPDATE SET hits = hits + 1,
		last_hit_at = excluded.last_hit_at, layer = excluded.layer, archived_at = 0,
		text = CASE WHEN ? != '' THEN excluded.text ELSE text END`,
		h.Project, h.Rule, text, string(h.Layer), h.Source, now, now, h.Text); err != nil {
		return fmt.Errorf("store: hit lesson %q of %s: %w", h.Rule, h.Project, err)
	}
	return nil
}

// ArchiveLessons moves the named lessons of project to the cold archive now (SCENARIOS QL-26, QL-27).
func (t *Tx) ArchiveLessons(ctx context.Context, project string, rules []string) error {
	for _, r := range rules {
		if err := t.lessonUpdate(ctx, project, r, `UPDATE lessons SET archived_at = ? WHERE project = ? AND rule = ?`,
			toDB(t.now), project, r); err != nil {
			return fmt.Errorf("store: archive lesson %q of %s: %w", r, project, err)
		}
	}
	return nil
}

// SetLessonProposal stores the check task that lesson rule of project opened (SCENARIOS QL-29).
func (t *Tx) SetLessonProposal(ctx context.Context, project, rule string, task model.TaskID) error {
	if err := t.lessonUpdate(ctx, project, rule, `UPDATE lessons SET proposal = ? WHERE project = ? AND rule = ?`,
		string(task), project, rule); err != nil {
		return fmt.Errorf("store: set the proposal of lesson %q of %s: %w", rule, project, err)
	}
	return nil
}

func (t *Tx) lessonUpdate(ctx context.Context, project, rule, query string, args ...any) error {
	res, err := t.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: lesson %q of project %s", ErrNotFound, rule, project)
	}
	return nil
}
