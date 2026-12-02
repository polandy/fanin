// Package storetest opens migrated test stores cheaply: it migrates one template database per process and copies it.
package storetest

import (
	"context"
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
		st, err := store.Open(context.Background(), tplPath, clock.NewManual(time.Unix(0, 0)))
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
	src, err := template()
	if err != nil {
		t.Fatalf("storetest: migrate template: %v", err)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("storetest: read template %s: %v", src, err)
	}
	dst := filepath.Join(t.TempDir(), dbFile)
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatalf("storetest: write %s: %v", dst, err)
	}
	st, err := store.Open(context.Background(), dst, clk)
	if err != nil {
		t.Fatalf("storetest: store.Open %s: %v", dst, err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("storetest: close: %v", err)
		}
	})
	return st
}
