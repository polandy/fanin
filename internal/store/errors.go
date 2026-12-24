package store

import (
	"errors"
	"fmt"
)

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
	// ErrHostKept means a task was placed on another host than the one it keeps (SCENARIOS LD-14).
	ErrHostKept = errors.New("store: task keeps its host")
	// ErrMigration is returned when the schema cannot be brought up to date.
	ErrMigration = errors.New("store: migration failed")
	// ErrSchemaMismatch is returned by a read-only Open when the stored schema is not the build's latest.
	ErrSchemaMismatch = errors.New("store: schema version mismatch")
	// ErrSchemaOlder is the ErrSchemaMismatch of a schema with pending migrations, which the next start of fanind applies.
	ErrSchemaOlder = fmt.Errorf("%w: pending migrations", ErrSchemaMismatch)
	// ErrStatsMoved is a stats update whose watermark another update moved while it derived; nothing was written.
	ErrStatsMoved = errors.New("store: stats watermark moved during the update")
)
