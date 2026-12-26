// Package storetest opens migrated test stores cheaply (it migrates one template database per process and copies
// it) and injects write faults and crashes through store.WithWriteHook.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/store"
)

const dbFile = "fanin.db"

var (
	once    sync.Once
	tplPath string
	tplErr  error
)

// template migrates a database once and returns its path; the files live for the test process.
func template() (string, error) {
	once.Do(func() {
		dir, err := os.MkdirTemp("", "fanin-storetest-")
		if err != nil {
			tplErr = err
			return
		}
		tplPath = filepath.Join(dir, dbFile)
		st, err := store.Open(context.Background(), tplPath, clock.NewManual(time.Unix(0, 0)), store.WithoutSync())
		if err != nil {
			tplErr = err
			return
		}
		tplErr = st.Close()
	})
	return tplPath, tplErr
}

// Open returns a migrated store in a fresh t.TempDir, closed when the test ends.
func Open(t testing.TB, clk clock.Clock) *store.Store {
	t.Helper()
	return OpenFile(t, Path(t), clk, nil)
}

// Path copies the migrated template to a fresh t.TempDir and returns the copy's path.
func Path(t testing.TB) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), dbFile)
	CopyTo(t, dst)
	return dst
}

// CopyTo writes a copy of the migrated template to dst, for a test that needs the database at a given path.
func CopyTo(t testing.TB, dst string) {
	t.Helper()
	src, err := template()
	if err != nil {
		t.Fatalf("storetest: migrate template: %v", err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatalf("storetest: copy template %s to %s: %v", src, dst, err)
	}
}

// copyFile copies src to dst in the kernel where it can: a Go buffer of that size is checked byte by byte under -race.
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	_, err = io.Copy(out, in)
	return err
}

// OpenFile opens the store at path without fsync, with the write hook, if not nil, and opts, and closes it when the
// test ends.
func OpenFile(t testing.TB, path string, clk clock.Clock, hook func(int, string) error, opts ...store.Option) *store.Store {
	t.Helper()
	opts = append([]store.Option{store.WithoutSync()}, opts...)
	if hook != nil {
		opts = append(opts, store.WithWriteHook(hook))
	}
	st, err := store.Open(context.Background(), path, clk, opts...)
	if err != nil {
		t.Fatalf("storetest: store.Open %s: %v", path, err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("storetest: close: %v", err)
		}
	})
	return st
}

// ErrCrash is the write error of a simulated crash: the harness that sees it stops the scheduler without any
// further write, reopens the same database file and starts a fresh scheduler.
var ErrCrash = errors.New("storetest: simulated crash")

// FailAt is a store.WithWriteHook hook that fails write n with err; every other write goes through.
func FailAt(n int, err error) func(int, string) error {
	return func(i int, op string) error {
		if i == n {
			return fmt.Errorf("fault at write %d (%s): %w", i, op, err)
		}
		return nil
	}
}

// CrashAt is a store.WithWriteHook hook that fails write n and every later one with ErrCrash: a crashed process
// writes nothing more.
func CrashAt(n int) func(int, string) error {
	return func(i int, op string) error {
		if i >= n {
			return fmt.Errorf("crash at write %d (%s): %w", i, op, ErrCrash)
		}
		return nil
	}
}
