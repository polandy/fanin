package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"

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

// WithQuickCheck makes a read-only Open run PRAGMA quick_check first, as a writable one always does.
func WithQuickCheck() Option { return func(c *openConfig) { c.checkFile = true } }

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

// MigrationBackupsKept is how many pre-N-to-M.bak files stay next to the database after a migration.
const MigrationBackupsKept = 2

// BackupMarginBytes is the free space a pre-migration backup needs beyond the size of the database.
const BackupMarginBytes = 64 << 20

// backupSuffixPattern matches exactly the tail of a pre-migration backup name: .pre-N-to-M.bak.
const backupSuffixPattern = `\.pre-([0-9]+)-to-([0-9]+)\.bak`

// BackupFile is one pre-migration backup next to the database.
type BackupFile struct {
	Path string
	Size int64
}

// preMigrationBackupPath is the file Open writes before it migrates the database at path from one version to another.
func preMigrationBackupPath(path string, from, to int) string {
	return fmt.Sprintf("%s.pre-%d-to-%d.bak", path, from, to)
}

// preMigrationBackup checks that the backup fits next to the database, then writes it.
func (s *Store) preMigrationBackup(ctx context.Context, from, to int) error {
	dest := preMigrationBackupPath(s.path, from, to)
	dir := filepath.Dir(dest)
	info, err := os.Stat(s.path)
	if err != nil {
		return fmt.Errorf("store: size of %s: %w", s.path, err)
	}
	free, err := s.freeSpace(dir)
	if err != nil {
		return fmt.Errorf("store: free space of %s: %w; fix the directory or free space there", dir, err)
	}
	need := uint64(info.Size()) + BackupMarginBytes
	if free < need {
		return fmt.Errorf("store: backup to %s needs %d bytes (database %d plus a %d margin) but %s has %d bytes free; "+
			"free disk space or delete old *.bak files there, then restart", dest, need, info.Size(), BackupMarginBytes, dir, free)
	}
	return s.Backup(ctx, dest)
}

// diskFree reports the bytes an unprivileged writer can still use in dir.
func diskFree(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("statfs %s: %w", dir, err)
	}
	return st.Bavail * uint64(st.Bsize), nil
}

// ListMigrationBackups lists the pre-N-to-M.bak files next to the database at path, oldest first. Only the exact
// name <db>.pre-N-to-M.bak counts.
func ListMigrationBackups(path string) ([]BackupFile, error) {
	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + backupSuffixPattern + `$`)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("store: list backups of %s: %w", path, err)
	}
	type found struct {
		BackupFile
		from, to int
	}
	var fs []found
	for _, e := range entries {
		m := re.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("store: stat backup %s: %w", e.Name(), err)
		}
		from, _ := strconv.Atoi(m[1])
		to, _ := strconv.Atoi(m[2])
		fs = append(fs, found{BackupFile{Path: filepath.Join(dir, e.Name()), Size: info.Size()}, from, to})
	}
	sort.Slice(fs, func(i, j int) bool {
		if fs[i].to != fs[j].to {
			return fs[i].to < fs[j].to
		}
		return fs[i].from < fs[j].from
	})
	out := make([]BackupFile, len(fs))
	for i, f := range fs {
		out[i] = f.BackupFile
	}
	return out, nil
}

// removeBackup deletes one backup file; tests replace it.
var removeBackup = os.Remove

// rotateMigrationBackups deletes all but the newest MigrationBackupsKept backups of the database at path. A
// failure is logged and never fails Open.
func rotateMigrationBackups(log *slog.Logger, path string) {
	files, err := ListMigrationBackups(path)
	if err != nil {
		log.Warn("store: rotate pre-migration backups: list failed", "error", err)
		return
	}
	for len(files) > MigrationBackupsKept {
		old := files[0]
		files = files[1:]
		if err := removeBackup(old.Path); err != nil {
			log.Warn("store: delete an old pre-migration backup failed", "file", old.Path, "error", err)
			continue
		}
		log.Info("store: deleted an old pre-migration backup", "file", old.Path, "bytes", old.Size)
	}
}

// WithFreeSpace replaces the probe that reports the free bytes of a directory before a pre-migration backup; for tests.
func WithFreeSpace(f func(dir string) (uint64, error)) Option {
	return func(c *openConfig) { c.freeSpace = f }
}

// WithLogger sets the logger for the pre-migration backup rotation; the default is slog.Default().
func WithLogger(l *slog.Logger) Option { return func(c *openConfig) { c.log = l } }

// backupDeps returns the free-space probe and the logger, with their defaults.
func (c *openConfig) backupDeps() (func(string) (uint64, error), *slog.Logger) {
	free, log := c.freeSpace, c.log
	if free == nil {
		free = diskFree
	}
	if log == nil {
		log = slog.Default()
	}
	return free, log
}
