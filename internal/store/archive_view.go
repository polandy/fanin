package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

// ArchiveView is a throwaway store that holds one archived task's rows, so the readers of a live task read it
// unchanged. Close removes it.
type ArchiveView struct {
	*Store
	Tombstone Tombstone
	dir       string
}

// Close closes the view and removes its files.
func (v *ArchiveView) Close() error {
	return errors.Join(v.Store.Close(), os.RemoveAll(v.dir))
}

// ArchivedTask opens the archived task id from dir as an ArchiveView (SCENARIOS OB-41). A task without a
// tombstone is ErrNotFound; a tombstone whose file or line cannot be read is that archive error, never ErrNotFound.
func (s *Store) ArchivedTask(ctx context.Context, id model.TaskID, files ArchiveFiles) (*ArchiveView, error) {
	ts, err := s.Tombstone(ctx, id)
	if err != nil {
		return nil, err
	}
	l, err := files.Find(ts.File, string(id))
	if err != nil {
		return nil, fmt.Errorf("store: read archived task %s from archive file %s: %w", id, ts.File, err)
	}
	return openView(ctx, s.clock, ts, l)
}

func openView(ctx context.Context, clk clock.Clock, ts Tombstone, l model.ArchiveLine) (_ *ArchiveView, err error) {
	dir, err := os.MkdirTemp("", "fanin-archive-view-*")
	if err != nil {
		return nil, fmt.Errorf("store: create the archive view directory: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	v, err := Open(ctx, filepath.Join(dir, "view.db"), clk, WithoutSync())
	if err != nil {
		return nil, err
	}
	if err := v.inTx(ctx, named("ArchiveView"), nil, func(tx *sql.Tx) error { return putLine(ctx, tx, l) }); err != nil {
		return nil, errors.Join(fmt.Errorf("store: load archived task %s: %w", l.Task, err), v.Close())
	}
	return &ArchiveView{Store: v, Tombstone: ts, dir: dir}, nil
}

// putLine inserts the rows of l, parents first; a table or column this schema lacks is ErrCorrupt.
func putLine(ctx context.Context, tx *sql.Tx, l model.ArchiveLine) error {
	for name := range l.Tables {
		if !slices.ContainsFunc(archiveTables, func(t archiveTable) bool { return t.name == name }) {
			return fmt.Errorf("%w: archived table %q is no archive table", ErrCorrupt, name)
		}
	}
	for _, t := range archiveTables {
		if len(l.Tables[t.name]) == 0 {
			continue
		}
		cols, err := tableColumns(ctx, tx, t.name)
		if err != nil {
			return err
		}
		put := putRow
		if t.name == tableEvents {
			put = putEvent
		}
		for _, r := range l.Tables[t.name] {
			if err := put(ctx, tx, t.name, cols, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// putRow inserts one archived row into table, whose columns are cols.
func putRow(ctx context.Context, tx *sql.Tx, table string, cols map[string]bool, r model.ArchiveRow) error {
	names := slices.Sorted(maps.Keys(r))
	args := make([]any, len(names))
	for i, c := range names {
		if !cols[c] {
			return fmt.Errorf("%w: archived %s column %q is no column of the table", ErrCorrupt, table, c)
		}
		args[i] = r[c]
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (`+strings.Join(names, ", ")+`) VALUES (`+
		placeholders(1, len(names))+`)`, args...); err != nil {
		return fmt.Errorf("store: put back an archived %s row: %w", table, err)
	}
	return nil
}

// The named columns of an archived event row that the events table keeps as ids.
const (
	eventColType    = "type"
	eventColProject = "project"
	eventColRun     = "run_id"
)

// putEvent inserts one archived event, mapping its type, project and run id onto this store's ids.
func putEvent(ctx context.Context, tx *sql.Tx, table string, cols map[string]bool, r model.ArchiveRow) error {
	named := make(map[string]string, 4)
	for _, c := range []string{eventColType, eventColProject, eventColRun, "task_id"} {
		v, ok := r[c].(string)
		if !ok {
			return fmt.Errorf("%w: archived event column %q is %T, want a string", ErrCorrupt, c, r[c])
		}
		named[c] = v
	}
	er, err := eventRowOf(ctx, tx, named[eventColType], named[eventColProject], model.TaskID(named["task_id"]),
		model.RunID(named[eventColRun]))
	if err != nil {
		return err
	}
	row := maps.Clone(r)
	for _, c := range []string{eventColType, eventColProject, eventColRun} {
		delete(row, c)
	}
	row["type_id"], row["project_id"], row["run_no"] = er.typeID, er.projectID, er.runNo
	if err := putRow(ctx, tx, table, cols, row); err != nil {
		return err
	}
	if er.runNo != runNoOther {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO event_run_ids (seq, run_id) VALUES (?, ?)`, r["seq"],
		named[eventColRun]); err != nil {
		return fmt.Errorf("store: put back the run id of an archived event: %w", err)
	}
	return nil
}

func tableColumns(ctx context.Context, q querier, table string) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, fmt.Errorf("store: read the columns of %s: %w", table, err)
	}
	names, err := scanAll(rows, func(sc scanner) (string, error) {
		var n string
		return n, sc.Scan(&n)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the columns of %s: %w", table, err)
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}
