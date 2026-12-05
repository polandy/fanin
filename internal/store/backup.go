package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// RestoreDoc is the section of the operator manual that explains how to restore a backup.
const RestoreDoc = "docs/user/operation.md#backup-and-restore"

// checkOK is the single row PRAGMA integrity_check and quick_check answer for a sound database.
const checkOK = "ok"

// primaryCode masks an extended SQLite result code down to its primary code.
const primaryCode = 0xff

// Backup writes a consistent copy of the database to dest: VACUUM INTO a temp file in dest's directory,
// PRAGMA integrity_check on the copy, then an atomic rename. On any error the temp file is removed and dest is
// left as it was. It works on a read-only store.
func (s *Store) Backup(ctx context.Context, dest string) (err error) {
	dir := filepath.Dir(dest)
	f, err := os.CreateTemp(dir, filepath.Base(dest)+".tmp-*")
	if err != nil {
		return fmt.Errorf("store: backup to %s: create a temp file in %s: %w; make the directory writable", dest, dir, err)
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(tmp))
		}
	}()
	if err := f.Close(); err != nil {
		return fmt.Errorf("store: backup to %s: close %s: %w", dest, tmp, err)
	}
	if err := s.vacuumInto(ctx, tmp); err != nil {
		return fmt.Errorf("store: backup to %s: %w", dest, err)
	}
	if err := checkCopy(ctx, tmp); err != nil {
		return fmt.Errorf("store: backup to %s: %w", dest, err)
	}
	if err := syncPath(tmp); err != nil {
		return fmt.Errorf("store: backup to %s: sync: %w", dest, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("store: backup to %s: %w", dest, err)
	}
	if err := syncPath(dir); err != nil {
		return fmt.Errorf("store: backup to %s: sync: %w", dest, err)
	}
	return nil
}

// vacuumInto writes a consistent copy to the empty file tmp. A read-only store lifts query_only for the copy
// only; its mode=ro connection still cannot write the database.
func (s *Store) vacuumInto(ctx context.Context, tmp string) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("take a connection: %w", err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if s.readOnly {
		if _, err := conn.ExecContext(ctx, `PRAGMA query_only(0)`); err != nil {
			return fmt.Errorf("lift query_only: %w", err)
		}
		defer func() {
			if _, qErr := conn.ExecContext(context.WithoutCancel(ctx), `PRAGMA query_only(1)`); qErr != nil {
				err = errors.Join(err, fmt.Errorf("restore query_only: %w", qErr))
			}
		}()
	}
	if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return fmt.Errorf("vacuum into %s: %w", tmp, err)
	}
	return nil
}

// checkCopy runs PRAGMA integrity_check on the file at path through its own connection.
func checkCopy(ctx context.Context, path string) (err error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
	if err != nil {
		return fmt.Errorf("open the copy %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	return check(ctx, db, path, "integrity_check")
}

// check runs PRAGMA pragma (integrity_check or quick_check) and wants the single answer "ok".
func check(ctx context.Context, q querier, path, pragma string) error {
	rows, err := q.QueryContext(ctx, "PRAGMA "+pragma)
	if err != nil {
		return fmt.Errorf("%s of %s: %w", pragma, path, err)
	}
	msgs, err := scanAll(rows, func(sc scanner) (string, error) {
		var m string
		return m, sc.Scan(&m)
	})
	if err != nil {
		return fmt.Errorf("%s of %s: %w", pragma, path, err)
	}
	if len(msgs) != 1 || msgs[0] != checkOK {
		return fmt.Errorf("%w: %s of %s: %s", ErrCorrupt, pragma, path, strings.Join(msgs, "; "))
	}
	return nil
}

// quickCheck runs PRAGMA quick_check on the open database; damage is ErrCorrupt naming path and RestoreDoc.
func (s *Store) quickCheck(ctx context.Context, path string) error {
	if err := check(ctx, s.db, path, "quick_check"); err != nil {
		return corruptFile(path, err)
	}
	return nil
}

// corruptFile wraps err as ErrCorrupt pointing to RestoreDoc when it reports a damaged or non-SQLite file.
func corruptFile(path string, err error) error {
	const restore = "; stop fanind and restore a backup, see " + RestoreDoc
	if errors.Is(err, ErrCorrupt) {
		return fmt.Errorf("%w"+restore, err)
	}
	var se *sqlite.Error
	if errors.As(err, &se) && (se.Code()&primaryCode == sqlite3.SQLITE_CORRUPT || se.Code()&primaryCode == sqlite3.SQLITE_NOTADB) {
		return fmt.Errorf("%w: %s: %w"+restore, ErrCorrupt, path, err)
	}
	return fmt.Errorf("store: open %s: %w", path, err)
}

// syncPath fsyncs a file or directory; the os errors name the path.
func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// preMigrationBackup is the file Open writes before it migrates the database at path from one version to another.
func preMigrationBackup(path string, from, to int) string {
	return fmt.Sprintf("%s.pre-%d-to-%d.bak", path, from, to)
}
