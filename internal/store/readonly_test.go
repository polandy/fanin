package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/polandy/fanin/internal/clock"
)

func schemaVersion(t *testing.T, s *Store) int {
	t.Helper()
	var v int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func migratedTo(t *testing.T, fsys fstest.MapFS) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fanin.db")
	s, err := open(context.Background(), path, clock.NewManual(t0), fsys)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadOnlyOpen covers SCENARIOS SQ-2 to SQ-5.
func TestReadOnlyOpen(t *testing.T) {
	ctx := context.Background()
	one := fstest.MapFS{mig1: {Data: []byte("CREATE TABLE a (x INTEGER);")}}
	two := fstest.MapFS{mig1: one[mig1], mig2: {Data: []byte("CREATE TABLE b (x INTEGER);")}}

	t.Run("SQ-2_current_schema_opens_and_reads", func(t *testing.T) {
		path := migratedTo(t, two)
		s, err := open(ctx, path, clock.NewManual(t0), two, ReadOnly())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if v := schemaVersion(t, s); v != 2 {
			t.Errorf("schema version = %d, want 2", v)
		}
	})

	t.Run("SQ-3_pending_migrations_are_not_applied", func(t *testing.T) {
		path := migratedTo(t, one)
		_, err := open(ctx, path, clock.NewManual(t0), two, ReadOnly())
		if !errors.Is(err, ErrSchemaMismatch) {
			t.Fatalf("open = %v, want ErrSchemaMismatch", err)
		}
		if !strings.Contains(err.Error(), "version 1") || !strings.Contains(err.Error(), "needs 2") {
			t.Errorf("error %q does not name both versions", err)
		}
		s, err := open(ctx, path, clock.NewManual(t0), one)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if v := schemaVersion(t, s); v != 1 {
			t.Errorf("schema version after the read-only open = %d, want 1", v)
		}
	})

	t.Run("SQ-4_newer_schema_is_a_mismatch", func(t *testing.T) {
		path := migratedTo(t, two)
		_, err := open(ctx, path, clock.NewManual(t0), one, ReadOnly())
		if !errors.Is(err, ErrSchemaMismatch) {
			t.Fatalf("open = %v, want ErrSchemaMismatch", err)
		}
	})

	t.Run("SQ-4_missing_database_is_an_error", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "none.db")
		if _, err := open(ctx, path, clock.NewManual(t0), one, ReadOnly()); err == nil {
			t.Fatal("open of a missing file succeeded")
		}
	})

	t.Run("SQ-5_a_write_fails", func(t *testing.T) {
		path := migratedTo(t, two)
		s, err := open(ctx, path, clock.NewManual(t0), two, ReadOnly())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if _, err := s.db.Exec(`INSERT INTO a (x) VALUES (1)`); err == nil {
			t.Fatal("write through a read-only store succeeded")
		}
		err = s.inTx(ctx, named("test"), nil, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO a (x) VALUES (1)`)
			return err
		})
		if err == nil {
			t.Fatal("transactional write through a read-only store succeeded")
		}
	})
}
