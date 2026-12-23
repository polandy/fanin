// Package store keeps fanin's state in one SQLite file: tasks, runs, events, project locks, holds, timers and
// owner questions. It is the single source of truth (see concept D3, docs/dev/spec/store.md).
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"

	"modernc.org/sqlite"
)

// BusyTimeout is how long a connection waits for another writer before SQLite returns SQLITE_BUSY.
const BusyTimeout = 5 * time.Second

const walMode = "wal"

// The store's sentinels.
var (
	// ErrNotFound is returned when the row asked for does not exist.
	ErrNotFound = errors.New("store: not found")
	// ErrLateRecorded is a late_result of a run and kind that already has one (SCENARIOS WD-20); nothing was written.
	ErrLateRecorded = errors.New("store: late result already recorded")
	// ErrInvalid is returned for a record that misses a field the store needs.
	ErrInvalid = errors.New("store: invalid record")
	// ErrRunLive is a run that would start on a slot a live run still holds; nothing was written.
	ErrRunLive = errors.New("store: a live run holds the slot")
	// ErrCorrupt is returned when a stored value cannot be read back or the database file is damaged.
	ErrCorrupt = errors.New("store: corrupt data")
	// ErrStaleRevision is a task write that names a revision another write has replaced; nothing was written.
	ErrStaleRevision = errors.New("store: stale task revision")
	// ErrMigration is returned when the schema cannot be brought up to date.
	ErrMigration = errors.New("store: migration failed")
	// ErrSchemaMismatch is returned by a read-only Open when the stored schema is not the build's latest.
	ErrSchemaMismatch = errors.New("store: schema version mismatch")
	// ErrStatsMoved is a stats update whose watermark another update moved while it derived; nothing was written.
	ErrStatsMoved = errors.New("store: stats watermark moved during the update")
)

// Store is an open fanin database. It is safe for concurrent use.
type Store struct {
	// keepTail writes a live run's tail out before the migration that drops runs.tail; nil has none (SQ-43).
	keepTail TailKeeper
	db       *sql.DB
	// reader is a query-only connection the stats update derives on, so it never holds db (SCENARIOS SF-35).
	reader *sql.DB
	cache  *cacheConnector
	// readerCache connects reader; nil on a read-only store, whose reader is db.
	readerCache *cacheConnector
	// reads is the read-only store Reader serves from, a pool of ReadPoolConns; nil on a read-only store.
	reads *Store
	// maint is the connection the WAL checkpoint runs on, so a reader it waits for never holds db.
	maint *sql.DB
	names *eventNames // the event dictionaries' names by id
	// path is the database file.
	path      string
	freeSpace func(dir string) (uint64, error) // see WithFreeSpace
	log       *slog.Logger                     // see WithLogger
	limits    openLimits
	clock     clock.Clock
	// readOnly is set by ReadOnly; Backup reads it.
	readOnly bool
	// cost answers the aliases and prices the ledger books with; nil is an empty table.
	cost func() model.CostTable

	mu       sync.Mutex
	released chan struct{}
	changed  chan struct{}
	// waiting is called each time WaitLock blocks; tests use it as their signal.
	waiting func()
	// writeHook and writes are WithWriteHook's hook and the count of the writes it saw.
	writeHook func(n int, op string) error
	writes    atomic.Int64
	// committed counts the committed writes of inTx and exec (WriteCount).
	committed atomic.Uint64
	// stats is the base StatsData keeps; statsLoads counts its reads of the tables (SCENARIOS SF-43).
	stats      statsCache
	statsLoads atomic.Int64
	// budget is the write budget of the observation events (SCENARIOS SQ-22).
	budget *eventBudget
	// observe receives the write waits and the states tasks leave; nil observes nothing (SCENARIOS OB-33, OB-35).
	observe atomic.Pointer[Observer]
	// phase derives the task phases each write stores; nil stores none (SetPhaser).
	phase atomic.Pointer[Phaser]
}

// Option tunes how Open sets up the database.
type Option func(*openConfig)

type openConfig struct {
	unsynced  bool
	readOnly  bool
	cost      func() model.CostTable
	writeHook func(n int, op string) error
	readHook  func(query string) error
	limits    openLimits
	freeSpace func(dir string) (uint64, error)
	log       *slog.Logger
	keepTail  TailKeeper
	// countPages is WithPageCount's; wrap, set by tests only, replaces the driver connector of db.
	countPages bool
	wrap       func(driver.Connector) driver.Connector
}

// WithoutSync stops SQLite from fsyncing each commit; for tests, a crash may lose the file.
func WithoutSync() Option { return func(c *openConfig) { c.unsynced = true } }

// WithWriteHook calls hook before each write transaction commits, with the running write count from 1 and the
// name of the Store method that writes; a non-nil error aborts that write and is returned to the caller. For tests
// only (internal/storetest); fanind never sets it.
func WithWriteHook(hook func(n int, op string) error) Option {
	return func(c *openConfig) { c.writeHook = hook }
}

// WithReadHook calls hook before each query of the store's writer connection, with the query text; a non-nil error
// fails that query and is returned to the caller. For tests only; fanind never sets it.
func WithReadHook(hook func(query string) error) Option {
	return func(c *openConfig) { c.readHook = hook }
}

// Queries counts the read queries the store has run; a test reads it before and after a call to bound the call's queries.
func (s *Store) Queries() int64 { return s.cache.queries.Load() }

// WriteHooked reports whether opts set a write hook.
func WriteHooked(opts ...Option) bool {
	var cfg openConfig
	for _, o := range opts {
		o(&cfg)
	}
	return cfg.writeHook != nil
}

// ReadOnly opens the database read-only and never migrates it: the schema must be this build's latest,
// else Open returns ErrSchemaMismatch. Only fanind migrates; the CLI opens read-only.
func ReadOnly() Option { return func(c *openConfig) { c.readOnly = true } }

// WithCost sets where the ledger reads its model aliases and prices, per booking so a reload applies at once.
func WithCost(f func() model.CostTable) Option { return func(c *openConfig) { c.cost = f } }

// Open opens or creates the database at path in WAL mode, checks it with PRAGMA quick_check and applies every
// pending migration after a backup to <path>.pre-<from>-to-<to>.bak, unless ReadOnly is given.
func Open(ctx context.Context, path string, clk clock.Clock, opts ...Option) (*Store, error) {
	return open(ctx, path, clk, migrationFS, opts...)
}

func open(ctx context.Context, path string, clk clock.Clock, migrations fs.FS, opts ...Option) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("%w: database path %q; give a file path without '?' or '#'", ErrInvalid, path)
	}
	var cfg openConfig
	for _, o := range opts {
		o(&cfg)
	}
	// auto_vacuum comes first: it only takes effect on a database that has no pages yet.
	dsn := fmt.Sprintf("file:%s?_pragma=auto_vacuum(%d)&_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)"+
		"&_pragma=journal_size_limit(%d)&_pragma=foreign_keys(1)&_txlock=immediate",
		path, AutoVacuumIncremental, BusyTimeout.Milliseconds(), JournalSizeLimit)
	if cfg.readOnly {
		dsn = fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(%d)&_pragma=foreign_keys(1)&_pragma=query_only(1)",
			path, BusyTimeout.Milliseconds())
	}
	if cfg.unsynced {
		dsn += "&_pragma=synchronous(OFF)"
	}
	base, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	cache := &cacheConnector{Connector: base, readHook: cfg.readHook, countPages: cfg.countPages}
	if cfg.wrap != nil {
		cache.Connector = cfg.wrap(base)
	}
	db := sql.OpenDB(cache)
	// One writer connection, as SQLite serialises writers anyway; a read-only store is a read pool.
	db.SetMaxOpenConns(1)
	if cfg.readOnly {
		db.SetMaxOpenConns(ReadPoolConns)
	}
	reader := db
	var readerCache *cacheConnector
	if !cfg.readOnly {
		rc, err := sqlite.NewConnector(fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=query_only(1)",
			path, BusyTimeout.Milliseconds()))
		if err != nil {
			return nil, errors.Join(fmt.Errorf("store: open the reader of %s: %w", path, err), db.Close())
		}
		readerCache = &cacheConnector{Connector: rc, countPages: cfg.countPages}
		reader = sql.OpenDB(readerCache)
		reader.SetMaxOpenConns(1)
	}
	if cfg.limits == (openLimits{}) {
		cfg.limits = openLimits{vacuumCap: VacuumPageCap, vacuumMin: VacuumFreelistMin, checkpointBusy: BusyTimeout.Milliseconds(), walMin: WALCheckpointMin}
	}
	maint := db
	if !cfg.readOnly {
		mdsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_size_limit(%d)",
			path, cfg.limits.checkpointBusy, JournalSizeLimit)
		if cfg.unsynced {
			mdsn += "&_pragma=synchronous(OFF)"
		}
		mc, err := sqlite.NewConnector(mdsn)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("store: open the maintenance connection of %s: %w", path, err), reader.Close(), db.Close())
		}
		maint = sql.OpenDB(mc)
		maint.SetMaxOpenConns(1)
	}
	s := &Store{db: db, maint: maint, path: path, limits: cfg.limits, reader: reader, cache: cache, readerCache: readerCache, names: newEventNames(), clock: clk, readOnly: cfg.readOnly, cost: cfg.cost, writeHook: cfg.writeHook, released: make(chan struct{}), changed: make(chan struct{}), waiting: func() {}, budget: newEventBudget()}
	s.freeSpace, s.log = cfg.backupDeps()
	s.keepTail = cfg.keepTail
	if err := s.init(ctx, path, migrations, cfg.readOnly); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	if !cfg.readOnly {
		poolOpts := []Option{ReadOnly(), WithCost(cfg.cost)}
		if cfg.countPages {
			poolOpts = append(poolOpts, WithPageCount())
		}
		reads, err := open(ctx, path, clk, migrations, poolOpts...)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("store: open the read pool of %s: %w", path, err), s.Close())
		}
		s.reads = reads
	}
	return s, nil
}

func (s *Store) init(ctx context.Context, path string, migrations fs.FS, readOnly bool) error {
	if readOnly {
		if err := checkSchema(ctx, s.db, migrations); err != nil {
			return fmt.Errorf("store: open %s read-only: %w", path, err)
		}
		return nil
	}
	var mode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return corruptFile(path, err)
	}
	if mode != walMode {
		return fmt.Errorf("store: open %s: journal mode %q, want %q; use a file on a local disk", path, mode, walMode)
	}
	if err := s.quickCheck(ctx, path); err != nil {
		return err
	}
	from, to, err := migrate(ctx, s.db, migrations, func(from, to int) error {
		if err := s.preMigrationBackup(ctx, from, to); err != nil {
			return err
		}
		if from >= tailColumnMigration && from < tailFileMigration && to >= tailFileMigration {
			return s.exportLiveTails(ctx)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.rebuildEvents(ctx); err != nil {
		return err
	}
	if from > 0 && from < to {
		rotateMigrationBackups(s.log, path)
	}
	if from > 0 && from < hintDedupMigration && to >= hintDedupMigration {
		if err := s.dedupRunHints(ctx); err != nil {
			return err
		}
	}
	if err := s.confirmLegacyDecisions(ctx, to); err != nil {
		return err
	}
	return s.moveLegacyCIRuns(ctx)
}

// querier is what *sql.DB and *sql.Tx share, so reads work inside and outside a transaction.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// inTx runs fn in one write transaction and commits it when fn returns nil; op names the write for the write hook.
func (s *Store) inTx(ctx context.Context, op func() string, fn func(tx *sql.Tx) error) error {
	asked := s.clock.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	s.observer().StoreWait(s.clock.Now().Sub(asked))
	err = fn(tx)
	if err == nil {
		err = s.beforeWrite(op())
	}
	if err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("store: rollback: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	s.committed.Add(1)
	return nil
}

// WriteCount counts the committed writes since Open, so a reader can tell that state changed without an event,
// such as a lock or a lease (SCENARIOS AC-18).
func (s *Store) WriteCount() uint64 { return s.committed.Load() }

// named is the op of a write named after its Store method.
func named(op string) func() string { return func() string { return op } }

// beforeWrite calls the write hook, if set, with the next write count.
func (s *Store) beforeWrite(op string) error {
	if s.writeHook == nil {
		return nil
	}
	if err := s.writeHook(int(s.writes.Add(1)), op); err != nil {
		return fmt.Errorf("store: write %s: %w", op, err)
	}
	return nil
}

// exec runs one write statement outside a transaction, after the write hook.
func (s *Store) exec(ctx context.Context, op, query string, args ...any) (sql.Result, error) {
	if err := s.beforeWrite(op); err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err == nil {
		s.committed.Add(1)
	}
	return res, err
}

func toDB(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func fromDB(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n).UTC()
}

func boolToDB(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// scanAll reads every row with scan and closes rows.
func scanAll[T any](rows *sql.Rows, scan func(scanner) (T, error)) (out []T, err error) {
	defer func() {
		if cerr := rows.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("store: close rows: %w", cerr)
		}
	}()
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("store: read row: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read rows: %w", err)
	}
	return out, nil
}

func notFound(err error, what, id string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s %q", ErrNotFound, what, id)
	}
	return fmt.Errorf("store: read %s %q: %w", what, id, err)
}

func corrupt(what, id string, err error) error {
	return fmt.Errorf("%w: %s %q: %w", ErrCorrupt, what, id, err)
}

// op is the write hook's op of a transition: Transition with the event types it appended.
func (t *Tx) op() string { return "Transition(" + strings.Join(t.written, ",") + ")" }

// Changed returns a channel that is closed after the next committed Transition. Take it before reading, then
// wait on it, so a commit in between is never missed.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

func (s *Store) signalChanged() {
	s.mu.Lock()
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}
