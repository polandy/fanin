package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Plan is one stored revision of a plan task.
type Plan struct {
	TaskID   model.TaskID
	Revision int
	// JSON is the plan as the plan package encodes it; the store does not read it.
	JSON string
	// Feedback is the owner's answer to the previous revision; empty for revision 1.
	Feedback   string
	QuestionID string
	CreatedAt  time.Time
}

const planColumns = `task_id, revision, plan, feedback, question_id, created_at`

// AddPlan stores revision p.Revision of a plan task; a revision that exists is an error.
func (t *Tx) AddPlan(ctx context.Context, p Plan) error {
	if p.TaskID == "" || p.Revision < 1 || strings.TrimSpace(p.JSON) == "" || p.QuestionID == "" {
		return fmt.Errorf("%w: plan revision %d of task %q; set TaskID, Revision from 1, JSON and QuestionID",
			ErrInvalid, p.Revision, p.TaskID)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO plans (`+planColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		string(p.TaskID), p.Revision, p.JSON, p.Feedback, p.QuestionID, toDB(t.now)); err != nil {
		return fmt.Errorf("store: add plan revision %d of task %q: %w", p.Revision, p.TaskID, err)
	}
	return nil
}

// LatestPlan reads the newest revision of a plan task; none is ErrNotFound.
func (s *Store) LatestPlan(ctx context.Context, task model.TaskID) (Plan, error) {
	var (
		p       Plan
		id      string
		created int64
	)
	err := s.db.QueryRowContext(ctx, `SELECT `+planColumns+` FROM plans WHERE task_id = ?
		ORDER BY revision DESC LIMIT 1`, string(task)).Scan(&id, &p.Revision, &p.JSON, &p.Feedback, &p.QuestionID,
		&created)
	if err != nil {
		return Plan{}, notFound(err, "plan of task", string(task))
	}
	p.TaskID, p.CreatedAt = model.TaskID(id), fromDB(created)
	return p, nil
}
