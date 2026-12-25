package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

// see SCENARIOS WD-41
func TestIsFault(t *testing.T) {
	db, err := sql.Open("sqlite", "file::memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	db.SetMaxOpenConns(1)
	exec := func(stmt string) error {
		_, err := db.ExecContext(context.Background(), stmt)
		return err
	}
	for _, stmt := range []string{`CREATE TABLE a (id INTEGER UNIQUE)`, `CREATE TABLE b (id INTEGER)`, `INSERT INTO a VALUES (1)`,
		`CREATE TRIGGER deny BEFORE INSERT ON b BEGIN SELECT RAISE(ABORT, 'no'); END`} {
		if err := exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"unreadable_table", exec(`SELECT * FROM gone`), true},
		{"refused_write", exec(`INSERT INTO b VALUES (1)`), true},
		{"violated_constraint", exec(`INSERT INTO a VALUES (1)`), false},
		{"corrupt_value", ErrCorrupt, true},
		{"lost_connection", sql.ErrConnDone, true},
		{"missing_row", ErrNotFound, false},
		{"other_error", errors.New("probe exploded"), false},
		{"no_error", nil, false},
	} {
		t.Run("WD-41_"+tc.name, func(t *testing.T) {
			err := tc.err
			if err != nil {
				err = fmt.Errorf("wrapped: %w", err)
			}
			if got := IsFault(err); got != tc.want {
				t.Errorf("IsFault(%v) = %t, want %t", err, got, tc.want)
			}
		})
	}
}
