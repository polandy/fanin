package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// StopClassFunc names the class-table row of a question of task.
type StopClassFunc func(q model.OwnerQuestion, task model.Task) model.StopClass

// WithStopClass stamps every question_asked with the class f names (SCENARIOS AU-40).
func WithStopClass(f StopClassFunc) Option { return func(c *openConfig) { c.stopClass = f } }

// askedClass is the stop class stamped on the question_asked event of question id of task; empty when it has none.
func (t *Tx) askedClass(ctx context.Context, task model.TaskID, id string) (string, error) {
	var class string
	err := t.tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(attrs, '$.class'), '') FROM events e
		WHERE e.task_id = ? AND e.type_id = `+typeID+`
		AND CASE WHEN json_valid(attrs) THEN json_extract(attrs, '$.question') = ? END ORDER BY e.seq DESC LIMIT 1`,
		string(task), string(model.EventQuestionAsked), id).Scan(&class)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: read the stop class of question %q: %w", id, err)
	}
	return class, nil
}
