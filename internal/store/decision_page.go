package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// DecisionQuery selects a page of the decisions log, newest first.
type DecisionQuery struct {
	// Project, State and Text filter; empty matches all. Text matches the question, the chosen label or the task id.
	Project, State, Text string
	// Before is the cursor from the previous page; empty starts at the newest.
	Before string
	// Limit is the page size; callers pass a positive one.
	Limit int
}

// DecisionPage is one page of the log: the decisions, how many match in all, and the cursor of the next page ("" at the end).
type DecisionPage struct {
	Decisions  []model.Decision
	Total      int
	NextBefore string
}

// DecisionsPage reads one page of the decisions log, newest first, ordered by (decided_at, rowid). Before is
// "<decided_at>.<rowid>" of the last row of the page before.
func (s *Store) DecisionsPage(ctx context.Context, q DecisionQuery) (DecisionPage, error) {
	var (
		where []string
		args  []any
	)
	if q.Project != "" {
		where = append(where, "project = ?")
		args = append(args, q.Project)
	}
	if q.State != "" {
		where = append(where, "state = ?")
		args = append(args, q.State)
	}
	if q.Text != "" {
		like := "%" + likeEscaper.Replace(q.Text) + "%"
		where = append(where, `(question LIKE ? ESCAPE '\' OR task_id LIKE ? ESCAPE '\' OR
			json_extract(options, '$[' || chosen || '].Label') LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var page DecisionPage
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM decisions`+cond, args...).Scan(&page.Total); err != nil {
		return DecisionPage{}, fmt.Errorf("store: count decisions: %w", err)
	}
	if q.Before != "" {
		at, rowid, ok := strings.Cut(q.Before, ".")
		a, errA := strconv.ParseInt(at, 10, 64)
		r, errR := strconv.ParseInt(rowid, 10, 64)
		if !ok || errA != nil || errR != nil {
			return DecisionPage{}, fmt.Errorf("%w: before %q is no cursor; send the next_before of the previous page", ErrInvalid, q.Before)
		}
		if cond == "" {
			cond = " WHERE "
		} else {
			cond += " AND "
		}
		cond += "(decided_at < ? OR (decided_at = ? AND rowid < ?))"
		args = append(args, a, a, r)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+decisionColumns+`, decided_at, rowid FROM decisions`+cond+
		` ORDER BY decided_at DESC, rowid DESC LIMIT ?`, append(args, q.Limit+1)...)
	if err != nil {
		return DecisionPage{}, fmt.Errorf("store: read the decisions log: %w", err)
	}
	defer rows.Close()
	var lastKey string
	for rows.Next() {
		var at, rowid int64
		d, err := scanDecision(rowScan{rows, []any{&at, &rowid}})
		if err != nil {
			return DecisionPage{}, err
		}
		if len(page.Decisions) == q.Limit {
			page.NextBefore = lastKey
			break
		}
		page.Decisions = append(page.Decisions, d)
		lastKey = fmt.Sprintf("%d.%d", at, rowid)
	}
	return page, rows.Err()
}

// likeEscaper escapes the LIKE wildcards of a search text.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// rowScan scans the decision columns and then extra ones.
type rowScan struct {
	rows  *sql.Rows
	extra []any
}

func (r rowScan) Scan(dest ...any) error { return r.rows.Scan(append(dest, r.extra...)...) }
